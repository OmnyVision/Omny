package notification

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func TestAlertDeliveryWebhook(t *testing.T) {
	ctx := t.Context()
	w, err := newWebhookSender(ctx, map[string]any{"url": "https://8.8.8.8/hook", "headers": map[string]any{"iDEmpotency-KEY": "legacy"}})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	accepted := map[string]bool{}
	w.client.Transport = roundTrip(func(req *http.Request) (*http.Response, error) {
		calls++
		var body map[string]string
		if err := json.NewDecoder(req.Body).Decode(&body); err != nil || len(body) != 3 || body["subject"] != "x" || body["body"] != "y" || body["to"] != "z" {
			t.Fatal("payload", err)
		}
		keys := req.Header.Values("Idempotency-Key")
		if len(keys) != 1 || keys[0] == "legacy" || req.GetBody != nil {
			t.Fatal("header or replay")
		}
		accepted[keys[0]] = true
		if calls == 1 {
			return nil, io.ErrUnexpectedEOF
		}
		return &http.Response{StatusCode: 204, Body: http.NoBody}, nil
	})
	for i, id := range []string{"first", "first", "second", "repeat"} {
		err := w.Send(ctx, Message{ID: id, Subject: "x", Body: "y", To: "z"})
		if (err != nil) != (i == 0) {
			t.Fatal(err)
		}
	}
	if calls != 4 || len(accepted) != 3 {
		t.Fatal(calls, len(accepted))
	}
}

func TestAlertDeliveryWebhookRedirect(t *testing.T) {
	for _, status := range []int{307, 308} {
		calls := 0
		w := WebhookSender{method: http.MethodPost, url: "https://example.test/first", client: &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
			calls++
			if req.URL.Path != "/first" || req.Method != "POST" {
				t.Fatal("unexpected redirect", req.URL)
			}
			return &http.Response{StatusCode: status, Header: http.Header{"Location": {"/next"}}, Body: http.NoBody}, nil
		})}}
		if err := w.Send(t.Context(), Message{ID: "operation"}); err == nil || calls != 1 {
			t.Fatal(status, calls, err)
		}
	}
}

func TestAlertDeliverySMTP(t *testing.T) {
	for _, stage := range []string{"greeting", "response", "refusal", "lost-response", "success", "quit-disconnect", "quit-timeout"} {
		t.Run(stage, func(t *testing.T) {
			ln, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer ln.Close()
			timeout := 3 * time.Second
			if stage == "quit-timeout" {
				timeout = time.Second
			}
			accepted := stage == "success" || strings.HasPrefix(stage, "quit-")
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				c, e := ln.Accept()
				if e != nil {
					done <- e
					return
				}
				defer c.Close()
				c.SetDeadline(time.Now().Add(4 * time.Second))
				r := bufio.NewReader(c)
				if stage != "greeting" {
					io.WriteString(c, "220 local\r\n")
					for _, reply := range []string{"250-local\r\n250 AUTH PLAIN", "235 ok", "250 ok", "250 ok", "354 data"} {
						if _, e = r.ReadString('\n'); e != nil {
							done <- e
							return
						}
						io.WriteString(c, reply+"\r\n")
					}
					found := false
					for {
						line, err := r.ReadString('\n')
						if err != nil {
							done <- err
							return
						}
						if line == "Message-ID: <operation@omny.local>\r\n" {
							found = true
						}
						if line == ".\r\n" {
							break
						}
					}
					if !found {
						done <- errors.New("message id")
						return
					}
					if stage == "lost-response" {
						done <- nil
						return
					}
					if accepted {
						io.WriteString(c, "250 ok\r\n")
						line, err := r.ReadString('\n')
						if err != nil || line != "QUIT\r\n" {
							done <- errors.New("missing QUIT")
							return
						}
						switch stage {
						case "quit-disconnect":
							done <- nil
							return
						case "quit-timeout":
							_, err = r.ReadByte()
							if !errors.Is(err, io.EOF) {
								done <- errors.New("connection survived deadline")
								return
							}
							done <- nil
							return
						}
						io.WriteString(c, "221 bye\r\n")
						done <- nil
						return
					}
					if stage == "refusal" {
						io.WriteString(c, "550 refused\r\n")
						done <- nil
						return
					}
				}
				cancel()
				_, e = r.ReadByte()
				if !errors.Is(e, io.EOF) {
					done <- errors.New("smtp socket not closed")
					return
				}
				done <- nil
			}()
			s := SMTPSender{server: ln.Addr().String(), username: "user", password: "local", from: "a@example.test"}
			err = s.Send(ctx, Message{ID: "operation", To: "b@example.test"})
			if (err == nil) != accepted {
				t.Fatal(stage, err)
			}
			if err = <-done; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAlertDeliveryScript(t *testing.T) {
	if os.Getenv("OMNY_MESSAGE_ID") == "child-check" {
		if os.Getenv("OMNY_SUBJECT") == "wait" {
			time.Sleep(time.Minute)
		}
		os.Exit(0)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := ScriptSender{command: exe + " -test.run=^TestAlertDeliveryScript$", allowlist: []string{exe}}
	msg := Message{ID: "child-check"}
	if err = s.Send(t.Context(), msg); err == nil {
		t.Fatal("disabled script")
	}
	s.enabled = true
	if err = s.Send(t.Context(), msg); err != nil {
		t.Fatal(err)
	}
	msg.Subject = "wait"
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Millisecond)
	defer cancel()
	start := time.Now()
	if err = s.Send(ctx, msg); err == nil || ctx.Err() == nil || time.Since(start) > 3*time.Second || strings.Contains(err.Error(), "child-check") {
		t.Fatal("script cancellation", err)
	}
}
