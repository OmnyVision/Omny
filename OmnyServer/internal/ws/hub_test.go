package ws

import (
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/rs/zerolog"
)

func TestSessionHandshake(t *testing.T) {
	for _, mode := range []string{"open", "valid", "invalid"} {
		t.Run(mode, func(t *testing.T) {
			var validate TokenValidator
			if mode != "open" {
				validate = func(token string) error {
					if token != "valid" {
						return errors.New("invalid token")
					}
					return nil
				}
			}
			hub := NewHub(zerolog.Nop(), validate)
			s := httptest.NewServer(hub)
			defer s.Close()
			c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(s.URL, "http"), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetReadDeadline(time.Now().Add(3 * time.Second))
			if mode != "open" {
				if err = c.WriteJSON(map[string]string{"type": "auth", "token": mode}); err != nil {
					t.Fatal(err)
				}
			}
			var reply map[string]string
			if err = c.ReadJSON(&reply); err != nil {
				t.Fatal(err)
			}
			if mode == "invalid" {
				if reply["type"] != "unauthorized" || reply["error"] != "unauthorized" {
					t.Fatal(reply)
				}
				_, _, err = c.ReadMessage()
				if !websocket.IsCloseError(err, 4401) {
					t.Fatal(err)
				}
				return
			}
			if reply["type"] != "ready" {
				t.Fatal(reply)
			}
			if err = c.WriteJSON(map[string]string{"type": "subscribe", "channel": "events"}); err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			defer close(done)
			go func() {
				ticker := time.NewTicker(5 * time.Millisecond)
				defer ticker.Stop()
				for {
					select {
					case <-ticker.C:
						hub.Broadcast("events", "control")
					case <-done:
						return
					}
				}
			}()
			var event map[string]string
			if err = c.ReadJSON(&event); err != nil || event["event"] != "control" {
				t.Fatal(event, err)
			}
		})
	}
}
