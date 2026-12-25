package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/rs/zerolog"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/trigger"
)

func TestIS47API(t *testing.T) {
	s, pg, db := newHistoryAPI(t)
	ctx := t.Context()
	post := func(expr string, want int) {
		w := httptest.NewRecorder()
		s.createTrigger(w, httptest.NewRequest("POST", "/api/v1/triggers", strings.NewReader(fmt.Sprintf(`{"description":"window","expression":%q}`, expr))))
		if w.Code != want || !json.Valid(w.Body.Bytes()) {
			t.Fatal(expr, w.Code, w.Body.String())
		}
	}
	for _, arg := range []string{"0s", "-1m", "5x", "5m,", "#0", "999999999999999999999h", "5m)tail("} {
		post("1=1 or {h:a.nodata("+arg+")}=1", 400)
	}
	post("{h:a.nodata(1h)}=1 or {h:unknown.avg(1m)}>0", 400)
	var empty bool
	if err := db.QueryRow(ctx, "select not exists(select from triggers) and not exists(select from functions) and not exists(select from trigger_schedule)").Scan(&empty); err != nil || !empty {
		t.Fatal(err)
	}
	post("{h:a.nodata(5m)}=1", 201)
	e := trigger.NewEngine(pg, nil, zerolog.Nop())
	e.SetClock(func() time.Time { return time.Unix(1000, 0) })
	if n, err := e.ProcessDue(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	get := func(handler http.HandlerFunc, path string, want int) {
		w := httptest.NewRecorder()
		handler(w, httptest.NewRequest("GET", "/api/v1/"+path, nil))
		var body struct{ Result []json.RawMessage }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &body) != nil || len(body.Result) != want {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	get(s.listProblems, "problems", 1)
	if err := pg.InsertHistory(ctx, []model.HistoryValue{{ItemID: 1, Clock: 990, Value: "1"}}); err != nil {
		t.Fatal(err)
	}
	get(s.queryHistory, "history?itemids=1&time_from=980&time_till=990", 1)
	get(s.listProblems, "problems", 1)
	if err := e.ProcessItem(ctx, 1); err != nil {
		t.Fatal(err)
	}
	get(s.listProblems, "problems", 0)
	get(s.listEvents, "events", 2)
}
