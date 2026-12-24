package alerter

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/api"
	"omny.dev/server/internal/auth"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

func TestAlertDeliveryRetryAPI(t *testing.T) {
	f := setup(t)
	f.queue()
	id := f.number("select alertid from alerts")
	post := retryEndpoint(t, f)
	f.sql("update alerts set status=2,retries=5")
	if post("", id) != 401 || post(auth.RoleOperator, id) != 403 || post(auth.RoleAdmin, id+1) != 404 {
		t.Fatal("access or missing row")
	}
	results := make(chan int, 2)
	for range 2 {
		go func() { results <- post(auth.RoleConfigAdmin, id) }()
	}
	codes := []int{<-results, <-results}
	slices.Sort(codes)
	if !slices.Equal(codes, []int{200, 409}) {
		t.Fatal(codes)
	}
	d := f.claim()
	if post(auth.RoleAdmin, id) != 409 {
		t.Fatal("active")
	}
	go func() { results <- post(auth.RoleAdmin, id) }()
	f.check(f.FinishDelivery(t.Context(), d, store.DeliveryResult{Status: 1, Outcome: 1, Retries: 6}))
	if <-results != 409 || post(auth.RoleAdmin, id) != 409 {
		t.Fatal("success overwritten")
	}
	f.sql("update alerts set retries=5,status=2")
	if post(auth.RoleAdmin, id) != 200 {
		t.Fatal("admin")
	}
	f.check(f.CloseProblem(t.Context(), f.tr, time.Now().Unix()))
	if post(auth.RoleAdmin, id) != 409 {
		t.Fatal("closed")
	}
	f.expect("select status=3 and idempotency_key=$1 and delivery_generation=$2 from alerts", d.IdempotencyKey, d.Generation)
}

func retryEndpoint(t *testing.T, f *fixture) func(string, uint64) int {
	mgr := auth.NewManager("local-test", time.Hour)
	s := api.New(f.Postgres, nil, zerolog.Nop())
	s.SetAuth(mgr)
	router := s.Router()

	return func(role string, id uint64) int {
		req := httptest.NewRequest("POST", fmt.Sprintf("/api/v1/alerts/%d/retry", id), nil)
		if role != "" {
			token, err := mgr.Issue(1, "test", role)
			if err != nil {
				t.Error(err)
				return 0
			}
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if strings.Contains(rec.Body.String(), "delivery_") {
			t.Error("lease exposed")
		}
		if rec.Code == 200 {
			var resp struct {
				Result model.Alert `json:"result"`
			}
			if json.Unmarshal(rec.Body.Bytes(), &resp) != nil || resp.Result.AlertID != id || resp.Result.Status != 0 || resp.Result.IdempotencyKey == "" || resp.Result.Retries != 5 {
				t.Error("retry response")
			}
		}
		if rec.Code == 409 && !strings.Contains(rec.Body.String(), "conflict") {
			t.Error("conflict code")
		}
		return rec.Code
	}

}
