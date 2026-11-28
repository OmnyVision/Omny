package ws

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/rs/zerolog"
)

// TokenValidator проверяет JWT-токен и возвращает ошибку, если он недействителен.
type TokenValidator func(token string) error

// Hub управляет WebSocket-клиентами и их подписками на каналы.
type Hub struct {
	mu       sync.RWMutex
	clients  map[*websocket.Conn]map[string]bool
	log      zerolog.Logger
	validate TokenValidator
}

// NewHub создаёт hub. Если validate задан, клиенты обязаны пройти auth-handshake.
func NewHub(log zerolog.Logger, validate TokenValidator) *Hub {
	return &Hub{clients: make(map[*websocket.Conn]map[string]bool), log: log, validate: validate}
}

// Broadcast отправляет данные всем клиентам, подписанным на канал.
func (h *Hub) Broadcast(channel string, payload any) {
	h.broadcast(channel, payload)
}

// BroadcastRaw отправляет сырой JSON-пейлоад всем клиентам, подписанным на канал.
// Используется для cross-process fan-out (NATS → WebSocket) без потери типов.
func (h *Hub) BroadcastRaw(channel string, raw json.RawMessage) {
	h.broadcast(channel, raw)
}

func (h *Hub) broadcast(channel string, event any) {
	data, err := json.Marshal(map[string]any{"channel": channel, "event": event})
	if err != nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for conn, chans := range h.clients {
		if chans[channel] {
			_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_ = conn.WriteMessage(websocket.TextMessage, data)
		}
	}
}

// ServeHTTP выполняет upgrade, auth-handshake и обрабатывает subscribe/unsubscribe.
func (h *Hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	upgrader := websocket.Upgrader{
		CheckOrigin: func(*http.Request) bool { return true },
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	// Auth-handshake: первый message должен быть {"type":"auth","token":"..."}.
	if h.validate != nil {
		_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
		if !h.authenticate(conn) {
			_ = conn.WriteJSON(map[string]string{"type": "unauthorized", "error": "unauthorized"})
			_ = conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4401, "unauthorized"), time.Now().Add(time.Second))
			return
		}
		_ = conn.SetReadDeadline(time.Time{})
	}

	h.mu.Lock()
	h.clients[conn] = make(map[string]bool)
	h.mu.Unlock()

	defer func() {
		h.mu.Lock()
		delete(h.clients, conn)
		h.mu.Unlock()
	}()

	if err := conn.WriteJSON(map[string]string{"type": "ready"}); err != nil {
		return
	}

	for {
		_, msg, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var m struct {
			Type    string `json:"type"`
			Channel string `json:"channel"`
		}
		if err := json.Unmarshal(msg, &m); err != nil {
			continue
		}
		switch m.Type {
		case "subscribe":
			h.mu.Lock()
			h.clients[conn][m.Channel] = true
			h.mu.Unlock()
		case "unsubscribe":
			h.mu.Lock()
			delete(h.clients[conn], m.Channel)
			h.mu.Unlock()
		}
	}
}

func (h *Hub) authenticate(conn *websocket.Conn) bool {
	_, msg, err := conn.ReadMessage()
	if err != nil {
		return false
	}
	var m struct {
		Type  string `json:"type"`
		Token string `json:"token"`
	}
	if err := json.Unmarshal(msg, &m); err != nil || m.Type != "auth" || m.Token == "" {
		return false
	}
	return h.validate(m.Token) == nil
}
