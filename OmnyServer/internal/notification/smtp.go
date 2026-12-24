package notification

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"time"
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

func (s *SMTPSender) Send(ctx context.Context, msg Message) error {
	to := msg.To
	if to == "" {
		to = s.from
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	host, _, err := net.SplitHostPort(s.server)
	if err != nil {
		return err
	}
	conn, err := new(net.Dialer).DialContext(ctx, "tcp", s.server)
	if err != nil {
		return err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	if err = conn.SetDeadline(deadline); err != nil {
		return err
	}
	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return err
	}
	defer client.Close()
	if ok, _ := client.Extension("STARTTLS"); ok {
		if err = client.StartTLS(&tls.Config{ServerName: host}); err != nil {
			return err
		}
	}
	if s.username != "" {
		if err = client.Auth(smtp.PlainAuth("", s.username, s.password, host)); err != nil {
			return err
		}
	}
	if err = client.Mail(s.from); err != nil {
		return err
	}
	if err = client.Rcpt(to); err != nil {
		return err
	}
	w, err := client.Data()
	if err != nil {
		return err
	}
	header := ""
	if msg.ID != "" {
		header = "Message-ID: <" + msg.ID + "@omny.local>\r\n"
	}
	if _, err = fmt.Fprintf(w, "From: %s\r\nTo: %s\r\n%sSubject: %s\r\n\r\n%s", s.from, to, header, msg.Subject, msg.Body); err != nil {
		return err
	}
	if err = w.Close(); err != nil {
		return err
	}
	// The relay acknowledged DATA. QUIT only ends the session and shares
	// the connection deadline, so its failure cannot revoke acceptance.
	_ = client.Quit()
	return nil
}
