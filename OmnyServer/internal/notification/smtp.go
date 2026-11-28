package notification

import (
	"context"
	"fmt"
	"net/smtp"
	"strings"
)

// SMTPSender отправляет email через SMTP.
type SMTPSender struct {
	server   string
	username string
	password string
	from     string
}

func newSMTPSender(cfg map[string]any) (*SMTPSender, error) {
	server := strVal(cfg, "server")
	if server == "" {
		return nil, fmt.Errorf("smtp media type requires 'server'")
	}
	from := strVal(cfg, "from")
	if from == "" {
		from = "omny@localhost"
	}
	return &SMTPSender{
		server:   server,
		username: strVal(cfg, "username"),
		password: strVal(cfg, "password"),
		from:     from,
	}, nil
}

func (s *SMTPSender) Send(_ context.Context, msg Message) error {
	to := msg.To
	if to == "" {
		to = s.from
	}
	body := fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\n\r\n%s",
		s.from, to, msg.Subject, msg.Body)

	var auth smtp.Auth
	if s.username != "" {
		host := s.server
		if i := strings.Index(host, ":"); i >= 0 {
			host = host[:i]
		}
		auth = smtp.PlainAuth("", s.username, s.password, host)
	}
	return smtp.SendMail(s.server, auth, s.from, []string{to}, []byte(body))
}
