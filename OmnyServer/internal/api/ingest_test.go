package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rs/zerolog"
	"omny.dev/pkg/protocol"
	"omny.dev/server/internal/cache"
	"omny.dev/server/internal/history"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

type importStore struct {
	store.Store
	legacy       int
	acknowledged int
}

func (s *importStore) InsertHistory(ctx context.Context, v []model.HistoryValue) error {
	s.legacy += len(v)
	return nil
}
func (s *importStore) CommitSamples(ctx context.Context, v []store.Sample) ([]store.Outcome, error) {
	s.acknowledged += len(v)
	return []store.Outcome{{SampleResult: protocol.SampleResult{SampleID: v[0].ID, Status: "stored"}}}, nil
}
func TestResumableImport(t *testing.T) {
	db := new(importStore)
	c := cache.New()
	c.AddHost(model.Host{HostID: 1, Name: "vm"})
	c.AddItem(model.Item{ItemID: 2, HostID: 1, Key: "cpu"})
	s := New(db, c, zerolog.Nop())
	s.SetWriter(history.NewWriter(db, zerolog.Nop()))
	for _, tc := range []struct {
		body  string
		code  int
		batch string
	}{
		{`{"values":[{"clock":1,"itemid":2,"value":"2"}]}`, 200, ""},
		{`{"batch_id":"b","values":[{"clock":1,"itemid":2,"sample_id":"a","value":"2"}]}`, 200, "b"},
		{`{"values":[{"clock":1,"sample_id":"a"}]}`, 400, ""},
		{`{"batch_id":"b","values":[{"clock":1,"itemid":2}]}`, 400, ""},
		{`{"values":[{"clock":1},{"value":"missing clock"}]}`, 400, ""},
		{`{"values":[{"clock":0}]}`, 400, ""},
		{`{"values":[{"clock":-1}]}`, 400, ""},
		{`{"batch_id":"b","values":[{"clock":1,"sample_id":"a"},{"sample_id":"b"}]}`, 400, ""},
		{`{"batch_id":"b","values":[{"clock":0,"sample_id":"a"}]}`, 400, ""},
		{`{"batch_id":"b","values":[{"clock":-1,"sample_id":"a"}]}`, 400, ""},
	} {
		w := httptest.NewRecorder()
		s.importHistory(w, httptest.NewRequest("POST", "/api/v1/history/import", strings.NewReader(tc.body)))
		if w.Code != tc.code {
			t.Fatalf("got %d: %s", w.Code, w.Body)
		}
		if tc.code == 200 {
			var reply struct {
				Result struct {
					Imported int
					Batch    string `json:"batch_id"`
					Results  []protocol.SampleResult
				}
			}
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
				t.Fatal(err)
			}
			if reply.Result.Imported != 1 || reply.Result.Batch != tc.batch {
				t.Fatal(reply)
			}
			if tc.batch != "" && (len(reply.Result.Results) != 1 || reply.Result.Results[0].Status != "stored") {
				t.Fatal(reply)
			}
		}
	}
	if db.acknowledged != 1 {
		t.Fatalf("acknowledged imports: %d", db.acknowledged)
	}
	if db.legacy != 1 {
		t.Fatalf("legacy imports: %d", db.legacy)
	}
}
