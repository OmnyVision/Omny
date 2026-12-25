package api

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

func TestIS47DiscoveryConflict(t *testing.T) {
	s, _, db := newHistoryAPI(t)
	ctx := t.Context()
	_, err := db.Exec(ctx, `insert into lld_rule(hostid,name,key_) values(1,'discovery','a');
 insert into item_prototypes(lld_ruleid,name,key_,type) values(1,'disk','disk[{#DEV}]',2);
 insert into history_text(itemid,clock,ns,value) values(1,100,0,'[{"{#DEV}":"sda"}]');
 insert into items(hostid,name,key_)values(1,'manual','disk[sda]')`)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	router.Post("/rules/{id}/run", s.runLLDRule)
	for _, params := range []string{"{}", `{"_lld_rule_id":"bad","_lld_discovery_key":"other"}`, `{"_lld_rule_id":999,"_lld_discovery_key":"short"}`} {
		if _, err := db.Exec(ctx, "update items set params=$1 where name='manual'", params); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/rules/1/run", nil))
		if w.Code != http.StatusConflict {
			t.Fatal(w.Code, w.Body.String())
		}
		var intact bool
		if err := db.QueryRow(ctx, "select count(*)=1 from items where itemid=3 and hostid=1 and key_='disk[sda]' and name='manual' and params=$1::jsonb", params).Scan(&intact); err != nil || !intact {
			t.Fatal(intact, err)
		}
	}
}
