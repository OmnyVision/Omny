package api

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"

	"github.com/rs/zerolog"
	"omny.dev/pkg/health"
	"omny.dev/webservice/internal/config"
	"omny.dev/webservice/internal/report"
)

const maxResponseSize = 10 << 20
const pageSize = 100

var bearer = regexp.MustCompile(`^(?i:Bearer) +[A-Za-z0-9._~+/-]+=*$`)
var changed = errors.New("inconsistent host pages")
var limitReached = errors.New("report limit exceeded")

type Server struct {
	cfg      config.Config
	log      zerolog.Logger
	client   *http.Client
	health   *health.Registry
	generate func(context.Context, string, []report.Host, int) ([]byte, error)
}

func New(cfg config.Config, log zerolog.Logger) *Server {
	cfg.ServerURL = strings.TrimRight(cfg.ServerURL, "/")
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	s := &Server{cfg: cfg, log: log, client: client, health: health.New(), generate: report.Generate}
	s.health.Register(health.NewCheck("omny-server", s.serverReady))
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health.HealthHandler())
	mux.HandleFunc("GET /readyz", s.health.ReadyHandler())
	mux.HandleFunc("GET /reports/hosts", s.hostsReport)
	return mux
}

func (s *Server) serverReady(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, "GET", s.cfg.ServerURL+"/readyz", nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("upstream readiness status %d", resp.StatusCode)
	}
	return nil
}

type upstreamStatus int

func (s upstreamStatus) Error() string { return fmt.Sprintf("upstream HTTP %d", s) }

func (s *Server) hostsReport(w http.ResponseWriter, r *http.Request) {
	id := rand.Text()
	w.Header().Set("X-Request-ID", id)
	log := s.log.With().Str("request_id", id).Str("route", "/reports/hosts").Logger()
	auth := r.Header.Values("Authorization")
	var token string
	if len(auth) == 1 && bearer.MatchString(auth[0]) {
		token = auth[0]
	} else if len(auth) != 0 || !s.cfg.Report.AllowAnonymous {
		log.Warn().Int("status", 401).Msg("invalid report authorization")
		w.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(w, "Unauthorized", 401)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), s.cfg.Report.Timeout)
	defer cancel()
	hosts, err := s.fetchHosts(ctx, token)
	status := http.StatusBadGateway
	var data []byte
	if err == nil && ctx.Err() == nil {
		status = http.StatusInternalServerError
		data, err = s.generate(ctx, "Отчёт по хостам", hosts, s.cfg.Report.MaxPDFPages)
	}
	if r.Context().Err() != nil {
		return
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		var upstream upstreamStatus
		event := log.Warn()
		if errors.As(err, &upstream) {
			event = event.Int("upstream_status", int(upstream))
			if upstream == 401 || upstream == 403 {
				status = int(upstream)
			}
		}
		if errors.Is(err, context.DeadlineExceeded) {
			status = 504
		}
		if status == 401 {
			w.Header().Set("WWW-Authenticate", "Bearer")
		}
		// Upstream bodies, headers and URLs can contain private data.
		event.Int("status", status).Bool("limit_exceeded", errors.Is(err, limitReached) || errors.Is(err, report.ErrPageLimit)).Msg("host report failed")
		http.Error(w, http.StatusText(status), status)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="hosts.pdf"`)
	w.Header().Set("Content-Type", "application/pdf")
	_, _ = w.Write(data)
}

type budget struct {
	pages int
	bytes int64
}

type page struct {
	Result []report.Host
	Total  *int
}

func (s *Server) readPage(ctx context.Context, token string, offset int, b *budget) (page, error) {
	var result page
	if b.pages == 0 || b.bytes <= 0 {
		return result, limitReached
	}
	b.pages--
	url := fmt.Sprintf("%s/api/v1/hosts?limit=%d&offset=%d", s.cfg.ServerURL, pageSize, offset)
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return result, err
	}
	if token != "" {
		req.Header.Set("Authorization", token)
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return result, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return result, upstreamStatus(resp.StatusCode)
	}
	limit := min(int64(maxResponseSize), b.bytes)
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	b.bytes -= int64(len(data))
	if int64(len(data)) > limit {
		return result, limitReached
	}
	if err != nil {
		return result, err
	}
	if err = json.Unmarshal(data, &result); err != nil {
		return result, err
	}
	if result.Total == nil || *result.Total < 0 || result.Result == nil || len(result.Result) > pageSize {
		return result, errors.New("invalid hosts page")
	}
	return result, nil
}

func (s *Server) fetchHosts(ctx context.Context, token string) ([]report.Host, error) {
	b := budget{s.cfg.Report.MaxPages, s.cfg.Report.MaxBytes}
	for attempt := 0; attempt < 2; attempt++ {
		hosts, err := s.collect(ctx, token, &b)
		if !errors.Is(err, changed) {
			return hosts, err
		}
	}
	return nil, changed
}
func (s *Server) collect(ctx context.Context, token string, b *budget) ([]report.Host, error) {
	var hosts []report.Host
	total := -1
	var last uint64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p, err := s.readPage(ctx, token, len(hosts), b)
		if err != nil {
			return nil, err
		}
		if *p.Total > s.cfg.Report.MaxHosts {
			return nil, limitReached
		}
		if total < 0 {
			total = *p.Total
		}
		if *p.Total != total || len(p.Result) > total-len(hosts) || (len(p.Result) == 0 && len(hosts) < total) {
			return nil, changed
		}
		for _, h := range p.Result {
			if h.HostID <= last {
				return nil, changed
			}
			last = h.HostID
		}
		hosts = append(hosts, p.Result...)
		if len(hosts) == total {
			return hosts, nil
		}
	}
}
