package bus

import (
	"context"
	"encoding/json"
	"time"

	"github.com/nats-io/nats.go"
	"github.com/rs/zerolog"
)

// Bus публикует события в NATS JetStream с доставкой at-least-once.
type Bus struct {
	conn   *nats.Conn
	js     nats.JetStreamContext
	stream string
	log    zerolog.Logger
}

// New подключается к NATS и создаёт поток JetStream, если его нет.
func New(url, stream string, log zerolog.Logger) (*Bus, error) {
	conn, err := nats.Connect(url, nats.Timeout(5*time.Second))
	if err != nil {
		return nil, err
	}
	js, err := conn.JetStream()
	if err != nil {
		conn.Close()
		return nil, err
	}

	// Проверяем, что поток существует, и создаём при необходимости.
	_, err = js.StreamInfo(stream)
	if err != nil {
		_, err = js.AddStream(&nats.StreamConfig{
			Name:     stream,
			Subjects: []string{stream + ".>"},
			Storage:  nats.FileStorage,
		})
		if err != nil {
			conn.Close()
			return nil, err
		}
	}

	return &Bus{conn: conn, js: js, stream: stream, log: log}, nil
}

// Publish публикует событие в указанный subject (доставка at-least-once).
func (b *Bus) Publish(subject string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = b.js.Publish(b.stream+"."+subject, data)
	return err
}

// PublishBroadcast публикует событие в core NATS subject (broadcast всем подписчикам).
// Используется для realtime-событий и синхронизации кэша (не требует at-least-once).
func (b *Bus) PublishBroadcast(subject string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return b.conn.Publish(b.stream+"."+subject, data)
}

// SubscribeBroadcast подписывается на core NATS subject (broadcast всем подписчикам).
func (b *Bus) SubscribeBroadcast(ctx context.Context, subject string, handler func(data []byte)) error {
	sub, err := b.conn.Subscribe(b.stream+"."+subject, func(m *nats.Msg) {
		handler(m.Data)
	})
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		_ = sub.Unsubscribe()
	}()
	return nil
}

// Subscribe подписывается на subject и вызывает handler для каждого сообщения.
func (b *Bus) Subscribe(ctx context.Context, subject string, handler func(data []byte)) error {
	sub, err := b.js.Subscribe(b.stream+"."+subject, func(m *nats.Msg) {
		handler(m.Data)
	}, nats.Durable("omny-"+subject))
	if err != nil {
		return err
	}
	go func() {
		<-ctx.Done()
		_ = sub.Unsubscribe()
	}()
	return nil
}

func (b *Bus) Close() {
	if b.conn != nil {
		b.conn.Close()
	}
}

// Healthy сообщает, подключено ли соединение NATS.
func (b *Bus) Healthy() bool {
	return b.conn != nil && b.conn.Status() == nats.CONNECTED
}
