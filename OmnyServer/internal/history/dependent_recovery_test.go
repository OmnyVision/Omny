package history

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/rs/zerolog"

	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

func TestDependentRollback(t *testing.T) {
	s := newSeries(t)
	s.exec(`update items set preprocessing='[{"type":5},{"type":11,"params":"9"}]' where itemid=2;
 alter table dependent_work add constraint fail check(false) not valid`)
	a := s.point("one", 0, "100")
	r, err := NewWriter(s.pg, zerolog.Nop()).Write(s.ctx, "batch", []store.Sample{a})
	s.check(err)
	if r.Results[0].Status != "retry" {
		t.Fatal(r)
	}
	s.expect("select not exists(select from ingest_receipts) and not exists(select from history) and not exists(select from dependent_inputs) and not exists(select from sample_owners)")
	s.exec("alter table dependent_work drop constraint fail")
	s.write(a)
	for _, table := range []string{"preprocessing_state", "dependent_work"} {
		predicate := "false"
		if table == "dependent_work" {
			predicate = "target_id<>3"
		}
		s.exec("alter table " + table + " add constraint fail check(" + predicate + ") not valid")
		s.step()
		s.expect(`select outcome is null and reason='storage' and available_at>created_at
 and not exists(select from preprocessing_state)
 and (select count(*) from dependent_inputs)=1
 and (select count(*) from history)=1 and (select count(*) from ingest_jobs)=1
 and (select count(*) from trend_work)=1 from dependent_work`)
		s.exec("alter table " + table + " drop constraint fail;update dependent_work set available_at=now()")
	}
	s.drain()
	s.expect("select attempt=3 and outcome='stored' from dependent_work where target_id=2")
	s.expect("select version=1 from preprocessing_state where item_id=2")
	s.expect("select count(*)=3 and min(value)=100 from history")
}

func TestDependentCrash(t *testing.T) {
	if os.Getenv("OMNY_DEPENDENT_CHILD") == "commit" {
		p, err := store.NewPostgres(t.Context(), os.Getenv("OMNY_TREND_TEST_DSN"))
		if err != nil {
			t.Fatal(err)
		}
		ok, err := p.ProcessDependent(t.Context())
		if !ok || err != nil {
			t.Fatal(ok, err)
		}
		os.Exit(37)
	}
	s := newSeries(t)
	a := s.point("a", 123, "21")
	s.write(a)
	child := exec.CommandContext(s.ctx, os.Args[0], "-test.run=^TestDependentCrash$")
	child.Env = append(os.Environ(), "OMNY_DEPENDENT_CHILD=commit", "OMNY_TREND_TEST_DSN="+s.dsn)
	var exit *exec.ExitError
	if !errors.As(child.Run(), &exit) || exit.ExitCode() != 37 {
		t.Fatal("child did not exit after commit")
	}
	s.expect("select count(*)=2 from history")
	s.expect("select count(*)=1 from dependent_work where outcome is null and target_id=3")
	s.pg.Close()
	s.pg = s.connect()
	s.write(a)
	s.drain()
	s.drain()
	s.snapshot(1, 1)
	s.expect("select count(*)=3 from ingest_jobs")
}

func TestDependentConcurrent(t *testing.T) {
	s := newSeries(t)
	s.exec(`update items set preprocessing='[{"type":5}]' where itemid=2`)
	peer := s.connect()
	s.write(s.point("a", 0, "100"), s.point("b", 1, "150"))
	// Hold the first edge at the state write, after claim.
	s.exec("begin;lock table preprocessing_state in access exclusive mode")
	defer s.exec("rollback")
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Second)
	defer cancel()
	done := make(chan error, 2)
	go func() { _, err := s.pg.ProcessDependent(ctx); done <- err }()
	for {
		var blocked bool
		s.check(s.db.QueryRow(ctx, "select exists(select from pg_locks where relation='preprocessing_state'::regclass and not granted)").Scan(&blocked))
		if blocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	ok, err := peer.ProcessDependent(ctx)
	s.check(err)
	if ok {
		t.Fatal("overtook locked head")
	}
	cancel()
	if <-done == nil {
		t.Fatal("committed despite cancellation")
	}
	s.exec("rollback")
	s.expect("select count(*)=0 from preprocessing_state")
	workers, stop := context.WithTimeout(s.ctx, 10*time.Second)
	defer stop()
	for _, p := range []*store.Postgres{s.pg, peer} {
		go func() { p.RunDependentJobs(workers, zerolog.Nop()); done <- nil }()
	}
	for {
		var n int
		s.check(s.db.QueryRow(workers, "select count(*) from dependent_work where outcome is null").Scan(&n))
		if n == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	stop()
	<-done
	<-done
	s.expect("select array_agg(value order by ns)=array[100,50]::float8[] from history where itemid=2")
	s.expect("select version=2 from preprocessing_state where item_id=2")
}

func TestDependentJournal(t *testing.T) {
	s := newSeries(t)
	dir := t.TempDir()
	j, err := OpenJournal(dir, NewWriter(s.pg, zerolog.Nop()))
	s.check(err)
	s.check(j.Append(s.point("", 123, "21").Value))
	j, err = OpenJournal(dir, NewWriter(s.connect(), zerolog.Nop()))
	s.check(err)
	s.check(j.replay(s.ctx))
	s.check(j.replay(s.ctx))
	s.expect("select count(*)=1 from history")
	s.drain()
	s.write(s.point("", 0, "21"))
	s.drain()
	s.snapshot(2, 1)
}

func TestDependentProducerOrder(t *testing.T) {
	s := newSeries(t)
	s.exec(`update items set value_type=4 where itemid=1;update items set preprocessing='[{"type":5}]' where itemid=2`)
	peer := s.connect()
	// Create the chunk before the barrier so its DDL cannot serialize the writers.
	s.exec("insert into history_text(itemid,clock,value) values (1,$1,'warmup')", s.clock)
	s.exec("delete from history_text where itemid=1")
	// A barrier after the first enqueue holds the transaction open before COMMIT.
	s.exec(`create function pause_input() returns trigger language plpgsql as $$
 begin perform pg_advisory_xact_lock(44001,1);return new;end $$;
 create trigger pause_input after insert on dependent_work for each row execute function pause_input()`)
	s.exec("begin;select pg_advisory_xact_lock(44001,1)")
	defer s.exec("rollback")
	ctx, cancel := context.WithTimeout(s.ctx, 10*time.Second)
	defer cancel()
	done := make(chan error, 2)
	submit := func(p *store.Postgres, sample store.Sample) {
		sample.Value.ValueType = model.ValueTypeText
		done <- p.InsertHistory(ctx, []model.HistoryValue{sample.Value})
	}
	go submit(s.pg, s.point("a", 1, "100"))
	wait := func(q string) {
		t.Helper()
		for {
			var blocked bool
			select {
			case err := <-done:
				t.Fatalf("producer returned before barrier: %v", err)
			default:
			}
			if err := s.db.QueryRow(ctx, q).Scan(&blocked); err != nil {
				t.Fatal(err, q)
			}
			if blocked {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	wait("select exists(select from pg_locks where locktype='advisory' and classid=44001 and not granted)")
	go submit(peer, s.point("b", 2, "150"))
	wait("select exists(select from pg_locks a join pg_locks b on b.pid=any(pg_blocking_pids(a.pid)) where a.locktype='advisory' and not a.granted and b.locktype='advisory' and b.classid=44001 and not b.granted)")
	s.expect("select not exists(select from history_text)")
	s.exec("commit")
	s.check(<-done)
	s.check(<-done)
	s.drain()
	s.expect("select array_agg(value order by ns)=array[100,50]::float8[] from history where itemid=2")
}
