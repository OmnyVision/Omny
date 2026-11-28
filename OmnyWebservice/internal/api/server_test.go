package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/webservice/internal/config"
	"omny.dev/webservice/internal/report"
)

func TestHostsReportUsesCallerAuthorization(t *testing.T) {
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/hosts" {
			http.NotFound(w, r)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer allowed":
			io.WriteString(w, `{"total":1,"result":[{"hostid":1,"name":"host"}]}`)
		case "Bearer denied":
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer upstream.Close()
	cfg := config.Default()
	cfg.ServerURL = upstream.URL
	s := New(cfg, zerolog.Nop())
	s.client.Transport = upstream.Client().Transport
	handler := s.Handler()
	for token, want := range map[string]int{"": 401, "Bearer denied": 403, "Bearer allowed": 200} {
		req := httptest.NewRequest(http.MethodGet, "/reports/hosts", nil)
		req.Header.Set("Authorization", token)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("status %d, want %d", rec.Code, want)
		}
		if want == 200 && !strings.HasPrefix(rec.Body.String(), "%PDF-") {
			t.Error("missing PDF")
		}
	}
}

func TestPagedReport(t *testing.T) {
	for _, tc := range []struct {
		name          string
		total, status int
		offsets       []int
	}{
		{"empty", 0, 200, []int{0}}, {"boundary", 100, 200, []int{0}}, {"full", 205, 200, []int{0, 100, 200}},
		{"short", 130, 200, []int{0, 65}}, {"unauthorized", 205, 401, []int{0, 100}}, {"denied", 205, 403, []int{0, 100}}, {"server", 205, 502, []int{0, 100}}, {"json", 205, 502, []int{0, 100}},
		{"duplicate", 205, 502, []int{0, 100, 0, 100}}, {"empty middle", 205, 502, []int{0, 100, 0, 100}}, {"changed", 205, 200, []int{0, 100, 0, 100, 200}}, {"host limit", 206, 502, []int{0}}, {"page budget", 205, 502, []int{0, 100}}, {"byte budget", 205, 502, []int{0}}, {"render", 0, 500, []int{0}}, {"redirect", 0, 502, []int{0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var offsets []int
			const token = "Bearer sensitive-test-token"
			u := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/v1/hosts" || r.URL.Query().Get("limit") != "100" || r.Header.Get("Authorization") != token || r.Header.Get("Cookie") != "" {
					t.Error("unexpected upstream request")
				}
				offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
				offsets = append(offsets, offset)
				total := tc.total
				size := min(100, total-offset)
				if tc.name == "short" {
					size = min(65, size)
				}
				if tc.name == "redirect" {
					http.Redirect(w, r, "/other", 302)
					return
				}
				if offset == 100 {
					switch tc.name {
					case "unauthorized":
						http.Error(w, token, 401)
						return
					case "denied":
						http.Error(w, token, 403)
						return
					case "server":
						http.Error(w, token, 500)
						return
					case "json":
						io.WriteString(w, "{")
						return
					case "duplicate", "page budget":
						offset--
					case "empty middle":
						size = 0
					case "changed":
						if len(offsets) == 2 {
							total--
						}
					}
				}
				hosts := make([]report.Host, size)
				for i := range hosts {
					hosts[i].HostID = uint64(offset + i + 1)
				}
				json.NewEncoder(w).Encode(map[string]any{"total": total, "result": hosts})
			}))
			defer u.Close()
			cfg := config.Default()
			cfg.ServerURL = u.URL
			cfg.Report.MaxHosts = 205
			if tc.name == "page budget" {
				cfg.Report.MaxPages = 2
			}
			if tc.name == "byte budget" {
				cfg.Report.MaxBytes = 20
			}
			var logs bytes.Buffer
			s := New(cfg, zerolog.New(&logs))
			s.client.Transport = u.Client().Transport
			s.generate = func(_ context.Context, _ string, hosts []report.Host, _ int) ([]byte, error) {
				if tc.name == "render" {
					return nil, errors.New(token)
				}
				if tc.status != 200 || len(hosts) != tc.total {
					t.Fatal("incomplete host list")
				}
				for i, h := range hosts {
					if h.HostID != uint64(i+1) {
						t.Fatal("incorrect ID")
					}
				}
				return []byte("%PDF"), nil
			}
			req := httptest.NewRequest("GET", "/reports/hosts", nil)
			req.Header.Set("Authorization", token)
			req.Header.Set("Cookie", "private=yes")
			w := httptest.NewRecorder()
			s.Handler().ServeHTTP(w, req)
			if w.Code != tc.status || !slices.Equal(offsets, tc.offsets) {
				t.Fatalf("HTTP %d, offsets %v", w.Code, offsets)
			}
			if tc.status != 200 && (w.Header().Get("Content-Disposition") != "" || strings.Contains(w.Body.String(), "%PDF")) {
				t.Fatal("partial PDF")
			}
			if strings.Contains(logs.String()+w.Body.String(), token) {
				t.Fatal("credential leaked")
			}
		})
	}
}

func TestReportCancellation(t *testing.T) {
	for _, deadline := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		calls := atomic.Int32{}
		u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if !deadline {
				cancel()
			}
			<-r.Context().Done()
		}))
		cfg := config.Default()
		cfg.ServerURL = u.URL
		cfg.Report.AllowAnonymous = true
		if deadline {
			cfg.Report.Timeout = 150 * time.Millisecond
		}
		s := New(cfg, zerolog.Nop())
		s.generate = func(context.Context, string, []report.Host, int) ([]byte, error) {
			t.Fatal("render after cancellation")
			return nil, nil
		}
		w := httptest.NewRecorder()
		s.Handler().ServeHTTP(w, httptest.NewRequest("GET", "/reports/hosts", nil).WithContext(ctx))
		cancel()
		u.Close()
		if calls.Load() != 1 || deadline && w.Code != 504 || !deadline && w.Body.Len() != 0 {
			t.Fatalf("deadline %v calls %d code %d", deadline, calls.Load(), w.Code)
		}
	}
}

func TestAnonymousDeploymentAndUnreachableServer(t *testing.T) {
	calls := 0
	u := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected authorization")
		}
		io.WriteString(w, `{"result":[],"total":0}`)
	}))
	cfg := config.Default()
	cfg.ServerURL = u.URL
	cfg.Report.AllowAnonymous = true
	handler := New(cfg, zerolog.Nop()).Handler()
	get := func(values ...string) int {
		req := httptest.NewRequest("GET", "/reports/hosts", nil)
		for _, value := range values {
			req.Header.Add("Authorization", value)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		return w.Code
	}
	if get("Basic bad") != 401 || get("Bearer a", "Bearer b") != 401 || get() != 200 {
		t.Fatal("anonymous authorization")
	}
	u.Close()
	if calls != 1 || get() != 502 {
		t.Fatal("unexpected upstream calls or transport error status")
	}
}
