package metrics

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPoolAndQueryMetrics(t *testing.T) {
	r := New()
	r.SetPoolStats(2, 10, 8, 10, 1, 15*time.Millisecond)
	r.ObserveQuery(5 * time.Millisecond)
	r.ObserveQuery(3 * time.Millisecond)

	rec := httptest.NewRecorder()
	r.Handler().ServeHTTP(rec, httptest.NewRequest("GET", "/metrics", nil))
	body := rec.Body.String()

	for _, want := range []string{
		"omny_db_pool_acquired 2",
		"omny_db_pool_total 10",
		"omny_db_pool_idle 8",
		"omny_db_pool_max 10",
		"omny_db_pool_wait_count 1",
		"omny_db_query_count 2",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in metrics output:\n%s", want, body)
		}
	}
}
