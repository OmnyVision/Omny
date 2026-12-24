package alerter

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog"

	"omny.dev/server/internal/notification"
)

func TestAlertDeliveryShutdownDuringRenew(t *testing.T) {
	for _, state := range []string{"live", "expired"} {
		t.Run(state, func(t *testing.T) {
			f := setup(t)
			f.queue()
			lock, err := pgx.Connect(t.Context(), f.dsn)
			f.check(err)
			defer lock.Close(context.Background())
			var log bytes.Buffer
			a := New(f.Postgres, zerolog.New(&log))
			a.ttl = 2400 * time.Millisecond
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			var ids []string
			released := make(chan error, 1)
			a.sender = senderFactory(sendFunc(func(m notification.Message) error {
				ids = append(ids, m.ID)
				_, err := lock.Exec(ctx, "begin;select from problem for update")
				f.check(err)
				start := time.Now()
				for f.number("select count(*) from pg_stat_activity where $1::integer=any(pg_blocking_pids(pid))", int(lock.PgConn().PID())) == 0 {
					if time.Since(start) > 1500*time.Millisecond {
						t.Fatal("renewal did not wait for the lock")
					}
					time.Sleep(10 * time.Millisecond)
				}
				go func() {
					time.Sleep(50 * time.Millisecond)
					cancel()
					time.Sleep(100 * time.Millisecond)
					release := "rollback"
					if state == "expired" {
						release = "update alerts set delivery_lease_until=clock_timestamp();commit"
					}
					_, err := lock.Exec(t.Context(), release)
					released <- err
				}()
				return nil
			}))
			a.processPending(ctx)
			if len(ids) != 1 {
				t.Fatalf("first worker sent %d times", len(ids))
			}
			f.check(<-released)
			t.Logf("after ACK status=%d live=%d history=%d logs=%s", f.number("select status from alerts"),
				f.number("select count(*) from alerts where delivery_lease_until>clock_timestamp()"),
				f.number("select count(*) from alert_deliveries"), log.String())
			if state == "expired" {
				f.expect("select status=0 and retries=0 and delivery_lease_until<=clock_timestamp() from alerts")
				f.expect("select count(*)=0 from alert_deliveries")
				if !strings.Contains(log.String(), "lease_lost") {
					t.Fatal(log.String())
				}
				return
			}
			f.expire()
			next := New(f.peer(), zerolog.Nop())
			next.sender = senderFactory(sendFunc(func(m notification.Message) error { ids = append(ids, m.ID); return nil }))
			next.processPending(t.Context())
			if len(ids) > 1 {
				t.Errorf("duplicate sends=%d sameID=%v", len(ids), ids[0] == ids[1])
			}
			f.expect("select count(*)=1 from alert_deliveries where status=1")
			f.expect("select status=1 and retries=1 and delivery_lease_until is null from alerts")
		})
	}
}

func TestAlertDeliverySMTPAccepted(t *testing.T) {
	f := setup(t)
	f.queue()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	f.check(err)
	defer ln.Close()
	f.sql("update media_types set type='smtp',config=jsonb_build_object('server',$1::text,'from','test@local')", ln.Addr().String())
	a := New(f.Postgres, zerolog.Nop())
	for i := range 2 {
		done := make(chan error, 1)
		go func() { done <- acceptWithoutQuitReply(ln) }()
		f.sql("update alerts set next_attempt_at=0")
		a.processPending(t.Context())
		select {
		case err := <-done:
			f.check(err)
		case <-time.After(4 * time.Second):
			t.Fatal("no SMTP transaction")
		}
		t.Logf("queued %d, status=%d retries=%d failed rows=%d", i+1, f.number("select status from alerts"),
			f.number("select retries from alerts"), f.number("select count(*) from alert_deliveries where status=2"))
		if f.number("select status from alerts") == 1 {
			break
		}
	}
	f.expect("select status=1 and retries=1 and delivery_lease_until is null from alerts")
	f.expect("select count(*)=1 and min(status)=1 from alert_deliveries")
}

func acceptWithoutQuitReply(ln net.Listener) error {
	c, err := ln.Accept()
	if err != nil {
		return err
	}
	defer c.Close()
	_, err = acceptSMTPData(c)
	return err
}

func TestAlertDeliveryEscalationShutdownAfterDATA(t *testing.T) {
	f := setup(t)
	f.step()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	f.check(err)
	defer ln.Close()
	f.sql("update media_types set type='smtp',config=jsonb_build_object('server',$1::text,'from','test@local')", ln.Addr().String())
	f.sql(`update escalation_steps set send_to='["a@local","b@local"]'`)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	var log bytes.Buffer
	deliveries := make(chan string, 5)
	end := make(chan error, 1)
	go func() {
		for i := 0; ; i++ {
			c, err := ln.Accept()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					end <- err
				} else {
					end <- nil
				}
				return
			}
			recipient, err := acceptSMTPData(c)
			if err == nil {
				deliveries <- recipient
				if i == 0 {
					cancel()
				} else {
					_, err = fmt.Fprint(c, "221 bye\r\n")
				}
			}
			c.Close()
			if err != nil {
				end <- err
				return
			}
		}
	}()
	first := New(f.Postgres, zerolog.New(&log))
	first.processPending(ctx)
	t.Logf("after 250 and shutdown: confirmations=%d, live=%d, history=%d, log=%s",
		f.number("select count(*) from escalation_recipient_progress"),
		f.number("select count(*) from alerts where delivery_lease_until>clock_timestamp()"),
		f.number("select count(*) from alert_deliveries"), log.String())
	if ctx.Err() != context.Canceled || len(deliveries) != 1 {
		t.Fatal("expected a single SMTP delivery before shutdown")
	}
	f.expect("select count(*)=1 from escalation_recipient_progress")
	f.expect("select count(*)=0 from alert_deliveries")
	f.expire()
	f.sql("update alerts set next_attempt_at=0")
	next := New(f.peer(), zerolog.New(&log))
	next.processPending(t.Context())
	ln.Close()
	f.check(<-end)
	close(deliveries)
	var got []string
	for address := range deliveries {
		got = append(got, address)
	}
	t.Logf("accepted=%v, successful steps=%d", got, f.number("select count(*) from alert_deliveries where status=1"))
	if !slices.Equal(got, []string{"a@local", "b@local"}) {
		t.Errorf("want one acceptance per recipient, got %v", got)
	}
	f.expect("select count(*)=1 and min(status)=1 from alert_deliveries")
}

func acceptSMTPData(c net.Conn) (string, error) {
	if err := c.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return "", err
	}
	r := bufio.NewReader(c)
	if _, err := fmt.Fprint(c, "220 local\r\n"); err != nil {
		return "", err
	}
	var to string
	for _, reply := range []string{"250 ok", "250 ok", "250 ok", "354 data"} {
		line, err := r.ReadString('\n')
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(line, "RCPT TO:") {
			to = strings.Trim(strings.TrimPrefix(line, "RCPT TO:"), " <>\r\n")
		}
		if _, err = fmt.Fprintf(c, "%s\r\n", reply); err != nil {
			return "", err
		}
	}
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return "", err
		}
		if line == ".\r\n" {
			break
		}
	}
	if _, err := fmt.Fprint(c, "250 queued\r\n"); err != nil {
		return "", err
	}
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(line) != "QUIT" {
		return "", fmt.Errorf("unexpected command %q", line)
	}
	return to, nil
}
