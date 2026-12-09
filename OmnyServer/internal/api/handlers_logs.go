package api

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"omny.dev/pkg/api"
)

// queryLogs возвращает логи ВМ с пагинацией (max 20) и фильтром по source.
func (s *Server) queryLogs(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	if s.logsRoute != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		mode, err := s.logsRoute.Mode(ctx)
		if err != nil || r.Header.Get("Omny-Logs-Forwarded") != "" {
			writeError(w, 503, api.NewError(api.CodeInternal, "logs unavailable"))
			return
		}
		if mode == "forward" {
			s.forwardLogs(ctx, w, r)
			return
		}
	}
	q := r.URL.Query()

	hostID, err := strconv.ParseUint(q.Get("hostid"), 10, 64)
	if err != nil || hostID == 0 {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "hostid required"))
		return
	}

	source := q.Get("source")

	var from, till int64
	if v := q.Get("from"); v != "" {
		from, _ = strconv.ParseInt(v, 10, 64)
	}
	if v := q.Get("till"); v != "" {
		till, _ = strconv.ParseInt(v, 10, 64)
	}

	limit := 20
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			limit = n
		}
	}
	if limit > 20 {
		limit = 20
	}

	offset := 0
	if v := q.Get("offset"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			offset = n
		}
	}

	entries, total, err := s.store.QueryLogs(r.Context(), hostID, source, from, till, limit, offset)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": entries, "total": total})
}

func (s *Server) forwardLogs(ctx context.Context, w http.ResponseWriter, r *http.Request) {
	target := url.URL{Scheme: "http", Host: s.logsHTTP, Path: "/api/v1/logs", RawQuery: r.URL.RawQuery}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err == nil && s.logsHTTP != "" {
		req.Header.Set("Authorization", r.Header.Get("Authorization"))
		req.Header.Set("Omny-Logs-Forwarded", "1")
		resp, e := http.DefaultTransport.RoundTrip(req)
		if e == nil {
			defer resp.Body.Close()
			w.Header().Set("Content-Type", resp.Header.Get("Content-Type"))
			w.WriteHeader(resp.StatusCode)
			io.Copy(w, resp.Body)
			return
		}
	}
	writeError(w, 503, api.NewError(api.CodeInternal, "logs unavailable"))
}
