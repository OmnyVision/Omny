package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/pkg/health"

	"omny.dev/webservice/internal/config"
	"omny.dev/webservice/internal/report"
)

// maxResponseSize — максимальный размер ответа от OmnyServer (байт).
const maxResponseSize = 10 * 1024 * 1024

// Server хранит зависимости веб-сервиса.
type Server struct {
	cfg    config.Config
	log    zerolog.Logger
	client *http.Client
	health *health.Registry
}

// New создаёт сервер HTTP-API веб-сервиса.
func New(cfg config.Config, log zerolog.Logger) *Server {
	s := &Server{cfg: cfg, log: log, client: &http.Client{Timeout: 10 * time.Second}}
	s.health = health.New()
	s.health.Register(health.NewCheck("omny-server", s.serverReady))
	return s
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.healthz)
	mux.HandleFunc("/readyz", s.health.ReadyHandler())
	mux.HandleFunc("/reports/hosts", s.hostsReport)
	return mux
}

func (s *Server) healthz(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// serverReady проверяет доступность omny-server.
func (s *Server) serverReady(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.ServerURL+"/healthz", nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("omny-server status %d", resp.StatusCode)
	}
	return nil
}

func (s *Server) hostsReport(w http.ResponseWriter, r *http.Request) {
	hosts, status, err := s.fetchHosts(r.Context(), r.Header.Get("Authorization"))
	if err != nil {
		s.log.Error().Err(err).Msg("fetch hosts failed")
		http.Error(w, http.StatusText(status), status)
		return
	}

	data, err := report.Generate("Omny Hosts Report", hosts)
	if err != nil {
		s.log.Error().Err(err).Msg("generate report failed")
		http.Error(w, "failed to generate report", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/pdf")
	w.Header().Set("Content-Disposition", `attachment; filename="hosts.pdf"`)
	_, _ = w.Write(data)
}

func (s *Server) fetchHosts(ctx context.Context, authorization string) ([]report.Host, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.ServerURL+"/api/v1/hosts", nil)
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	req.Header.Set("Authorization", authorization)
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, http.StatusBadGateway, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		status := http.StatusBadGateway
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			status = resp.StatusCode
		}
		return nil, status, fmt.Errorf("omny-server вернул статус %d", resp.StatusCode)
	}

	var body struct {
		Result []report.Host `json:"result"`
	}
	// Ограничиваем размер ответа.
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseSize)).Decode(&body); err != nil {
		return nil, http.StatusBadGateway, err
	}
	return body.Result, http.StatusOK, nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
