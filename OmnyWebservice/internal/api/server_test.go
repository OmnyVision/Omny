package api

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"omny.dev/webservice/internal/config"
)

func TestHostsReportUsesCallerAuthorization(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/hosts" {
			http.NotFound(w, r)
			return
		}
		switch r.Header.Get("Authorization") {
		case "Bearer allowed":
			io.WriteString(w, `{"result":[{"hostid":1,"name":"host"}]}`)
		case "Bearer denied":
			w.WriteHeader(http.StatusForbidden)
		default:
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer upstream.Close()
	handler := New(config.Config{ServerURL: upstream.URL}, zerolog.Nop()).Handler()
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
