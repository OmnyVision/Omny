package api

import (
	"context"
	"encoding/json"
	"expvar"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"omny.dev/logs/internal/store"
	contract "omny.dev/pkg/api"
	"omny.dev/pkg/health"
)

var readTime, reads expvar.Int

func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func Handler(db *pgxpool.Pool, secret string, timeout time.Duration, exists func(context.Context, uint64) (bool, error)) http.Handler {
	mux := http.NewServeMux()
	checks := health.New()
	checks.Register(health.NewCheck("logs_schema", func(ctx context.Context) error { return store.Ready(ctx, db) }))
	if exists != nil {
		checks.Register(health.NewCheck("host_catalogue", func(ctx context.Context) error { _, err := exists(ctx, 1); return err }))
	}
	mux.HandleFunc("GET /healthz", checks.HealthHandler())
	mux.HandleFunc("GET /readyz", checks.ReadyHandler())
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		var ingestMetrics json.RawMessage
		if v := expvar.Get("log_ingest"); v != nil {
			ingestMetrics = json.RawMessage(v.String())
		}
		respond(w, 200, map[string]any{"ingest": ingestMetrics, "query_us": readTime.Value(), "queries": reads.Value()})
	})
	key := []byte(secret)
	mux.HandleFunc("GET /api/v1/logs", func(w http.ResponseWriter, r *http.Request) {
		token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || token == "" {
			respond(w, 401, contract.NewError(contract.CodeUnauthorized, "missing token"))
			return
		}
		parsed, err := jwt.Parse(token, func(*jwt.Token) (any, error) { return key, nil }, jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
		if err != nil {
			respond(w, 401, contract.NewError(contract.CodeUnauthorized, "invalid token"))
			return
		}
		expires, _ := parsed.Claims.GetExpirationTime()
		q := r.URL.Query()
		host, err := strconv.ParseUint(q.Get("hostid"), 10, 63)
		if err != nil || host == 0 {
			respond(w, 400, contract.NewError(contract.CodeInvalidRequest, "hostid required"))
			return
		}
		filter := store.Filter{HostID: host, Source: q.Get("source"), Limit: 20}
		filter.From, _ = strconv.ParseInt(q.Get("from"), 10, 64)
		filter.Till, _ = strconv.ParseInt(q.Get("till"), 10, 64)
		if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 {
			filter.Limit = min(20, n)
		}
		if n, err := strconv.Atoi(q.Get("offset")); err == nil && n > 0 {
			filter.Offset = n
		}
		ctx, cancel := context.WithTimeout(r.Context(), timeout)
		defer cancel()
		started := time.Now()
		defer func() { readTime.Add(time.Since(started).Microseconds()); reads.Add(1) }()
		if exists != nil {
			present, err := exists(ctx, host)
			if err != nil {
				respond(w, 503, contract.NewError(contract.CodeInternal, "host catalogue unavailable"))
				return
			}
			if !time.Now().Before(expires.Time) {
				respond(w, 401, contract.NewError(contract.CodeUnauthorized, "expired token"))
				return
			}
			if !present {
				respond(w, 200, store.Page{})
				return
			}
		}
		page, err := store.QueryLogs(ctx, db, filter)
		if err != nil {
			slog.Error("query logs failed", "error", err)
			respond(w, 500, contract.NewError(contract.CodeInternal, "query logs failed"))
			return
		}
		if exists != nil {
			present, err := exists(ctx, host)
			if err != nil || !present {
				respond(w, 503, contract.NewError(contract.CodeInternal, "catalogue changed"))
				return
			}
		}
		if !time.Now().Before(expires.Time) {
			respond(w, 401, contract.NewError(contract.CodeUnauthorized, "expired token"))
			return
		}
		slog.Info("query logs", "hostid", host, "offset", filter.Offset, "returned", len(page.Result))
		respond(w, 200, page)
	})
	return mux
}
