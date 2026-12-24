package history

import (
	"context"
	"fmt"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"omny.dev/server/internal/alerting"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// Share the container outage in TestIngestRecovery, with independent data.
func prepareAlertRestart(t *testing.T, ctx context.Context, admin *pgx.Conn, dsn string) (*store.Postgres, func()) {
	t.Helper()
	schema := fmt.Sprintf("alert_restart_%d", time.Now().UnixNano())
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal("invalid test DSN")
	}
	params := u.Query()
	params.Set("search_path", schema+",public")
	u.RawQuery = params.Encode()
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		db, err := pgx.Connect(c, dsn)
		if err != nil {
			t.Error(err)
			return
		}
		defer db.Close(c)
		if _, err = db.Exec(c, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	pg, err := store.NewPostgres(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pg.Close)
	db, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close(ctx)
	if _, err = db.Exec(ctx, `INSERT INTO triggers(description,expression) VALUES ('restart','1>0');
 INSERT INTO actions(name) VALUES ('restart');
 INSERT INTO action_operations(actionid,op_type) SELECT actionid,'notify' FROM actions`); err != nil {
		t.Fatal(err)
	}
	var tr uint64
	if err = db.QueryRow(ctx, "SELECT triggerid FROM triggers").Scan(&tr); err != nil {
		t.Fatal(err)
	}
	pr, err := pg.CreateProblem(ctx, model.Problem{ObjectID: tr, Clock: time.Now().Unix()}, 0)
	if err != nil {
		t.Fatal(err)
	}
	job, err := pg.ClaimAlertJob(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := pg.PlanAlertJob(ctx, job, alerting.PlanOpening)
	if err != nil || len(keys) != 1 || job.EventID != pr.EventID {
		t.Fatal("missing alert plan", err)
	}
	return pg, func() {
		fresh, err := pgx.Connect(ctx, u.String())
		if err != nil {
			t.Fatal(err)
		}
		defer fresh.Close(ctx)
		tag, err := fresh.Exec(ctx, "UPDATE alert_event_jobs SET lease_until=now() WHERE eventid=$1 AND planned AND attempt=1 AND finished_at IS NULL", job.EventID)
		if err != nil || tag.RowsAffected() != 1 {
			t.Fatal("plan did not survive database restart", err)
		}
		verifyAlertRestart(t, ctx, pg)
		var done bool
		if err = fresh.QueryRow(ctx, "SELECT attempt=2 AND outcome='queued' FROM alert_event_jobs WHERE eventid=$1", job.EventID).Scan(&done); err != nil || !done {
			t.Fatal("job incomplete", err)
		}
	}
}

func verifyAlertRestart(t *testing.T, ctx context.Context, pg *store.Postgres) {
	t.Helper()
	alerts, err := pg.ListAlerts(ctx)
	if err != nil || len(alerts) != 0 {
		t.Fatal("unexpected alert before replay", err)
	}
	ok, err := alerting.ProcessNext(ctx, pg, zerolog.Nop())
	if err != nil || !ok {
		t.Fatal("resume planned job", err)
	}
	alerts, err = pg.ListAlerts(ctx)
	if err != nil || len(alerts) != 1 {
		t.Fatal("missing or duplicate alert", err)
	}
}
