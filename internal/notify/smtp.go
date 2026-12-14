package notify

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// SMTP sends plain-text email through an SMTP relay, with optional STARTTLS and PLAIN auth.
// Credentials are never logged or included in errors.
type SMTP struct {
	addr, host     string
	username, pass string
	from           mail.Address
	startTLS       bool
	timeout        time.Duration
	tlsConfig      *tls.Config
	now            func() time.Time
}

// SMTPOptions configures NewSMTP.
type SMTPOptions struct {
	Host, Username, Password, From string
	Port                           int
	StartTLS                       bool
}

// NewSMTP validates the options and builds the sender. From may be "Name <addr>" or a bare address.
func NewSMTP(o SMTPOptions) (*SMTP, error) {
	from, err := mail.ParseAddress(o.From)
	if err != nil {
		return nil, errors.New("smtp: from is not a valid address")
	}
	if o.Host == "" || o.Port <= 0 {
		return nil, errors.New("smtp: host and port are required")
	}
	return &SMTP{addr: net.JoinHostPort(o.Host, strconv.Itoa(o.Port)), host: o.Host, username: o.Username, pass: o.Password,
		from: *from, startTLS: o.StartTLS, timeout: 15 * time.Second, tlsConfig: &tls.Config{ServerName: o.Host, MinVersion: tls.VersionTLS12}, now: time.Now}, nil
}

// Send implements EmailSender.
func (s *SMTP) Send(ctx context.Context, m EmailMessage) error {
	to, err := mail.ParseAddress(m.To)
	if err != nil {
		return errors.New("smtp: recipient is not a valid address")
	}
	msg := s.compose(to, m)

	d := net.Dialer{Timeout: s.timeout}
	conn, err := d.DialContext(ctx, "tcp", s.addr)
	if err != nil {
		return fmt.Errorf("smtp: connect: %w", err)
	}
	deadline := s.now().Add(s.timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)
	c, err := smtp.NewClient(conn, s.host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp: greeting: %w", err)
	}
	defer func() { _ = c.Close() }()

	if s.startTLS {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("smtp: server does not offer STARTTLS")
		}
		if err := c.StartTLS(s.tlsConfig); err != nil {
			return fmt.Errorf("smtp: starttls: %w", err)
		}
	}
	if s.username != "" {
		if err := c.Auth(smtp.PlainAuth("", s.username, s.pass, s.host)); err != nil {
			return errors.New("smtp: authentication failed")
		}
	}
	if err := c.Mail(s.from.Address); err != nil {
		return fmt.Errorf("smtp: mail from: %w", err)
	}
	if err := c.Rcpt(to.Address); err != nil {
		return fmt.Errorf("smtp: rcpt to: %w", err)
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp: data: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("smtp: write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp: finish: %w", err)
	}
	if err := c.Quit(); err != nil {
		return nil //nolint:nilerr // the message was accepted; a failing QUIT is harmless
	}
	return nil
}

// compose builds the RFC 5322 message. Header values are stripped of line breaks (no header injection).
func (s *SMTP) compose(to *mail.Address, m EmailMessage) []byte {
	var b strings.Builder
	hdr := func(k, v string) { b.WriteString(k + ": " + noBreaks(v) + "\r\n") }
	hdr("From", s.from.String())
	hdr("To", to.String())
	hdr("Subject", mime.QEncoding.Encode("utf-8", noBreaks(m.Subject)))
	hdr("Date", s.now().UTC().Format(time.RFC1123Z))
	hdr("MIME-Version", "1.0")
	hdr("Content-Type", `text/plain; charset="utf-8"`)
	hdr("Content-Transfer-Encoding", "8bit")
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(strings.ReplaceAll(m.Body, "\r\n", "\n"), "\n", "\r\n"))
	b.WriteString("\r\n")
	return []byte(b.String())
}

func noBreaks(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}
