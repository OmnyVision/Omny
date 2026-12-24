package notification

import (
	"context"
	"fmt"

	"omny.dev/server/internal/model"
)

// Message — уведомление для доставки.
type Message struct {
	ID      string `json:"-"`
	Subject string
	Body    string
	To      string
}

// Sender — канал доставки уведомления.
type Sender interface {
	Send(ctx context.Context, msg Message) error
}

// NewSender создаёт отправителя по типу media type.
func NewSender(mt model.MediaType) (Sender, error) {
	return NewSenderContext(context.Background(), mt)
}

func NewSenderContext(ctx context.Context, mt model.MediaType) (Sender, error) {
	switch mt.Type {
	case "webhook":
		return newWebhookSender(ctx, mt.Config)
	case "smtp":
		return newSMTPSender(mt.Config)
	case "script":
		return newScriptSender(mt.Config)
	default:
		return nil, fmt.Errorf("unsupported media type: %s", mt.Type)
	}
}

func strVal(cfg map[string]any, key string) string {
	if v, ok := cfg[key].(string); ok {
		return v
	}
	return ""
}
