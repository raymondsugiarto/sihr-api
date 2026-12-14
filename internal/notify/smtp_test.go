package notify

import (
	"bufio"
	"context"
	"net"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// fakeSMTP is a minimal SMTP server (no TLS) that records the envelope and data.
type fakeSMTP struct {
	ln   net.Listener
	mu   sync.Mutex
	from string
	rcpt []string
	data string
	auth string
}

func newFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeSMTP{ln: ln}
	go f.serve()
	t.Cleanup(func() { _ = ln.Close() })
	return f
}

func (f *fakeSMTP) port() int { return f.ln.Addr().(*net.TCPAddr).Port }

func (f *fakeSMTP) serve() {
	conn, err := f.ln.Accept()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	r := bufio.NewReader(conn)
	say := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
	say("220 fake ESMTP")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		up := strings.ToUpper(line)
		f.mu.Lock()
		switch {
		case strings.HasPrefix(up, "EHLO"):
			f.mu.Unlock()
			say("250-fake")
			say("250 AUTH PLAIN")
			continue
		case strings.HasPrefix(up, "AUTH PLAIN"):
			f.auth = line
			say("235 ok")
		case strings.HasPrefix(up, "MAIL FROM:"):
			f.from = line
			say("250 ok")
		case strings.HasPrefix(up, "RCPT TO:"):
			f.rcpt = append(f.rcpt, line)
			say("250 ok")
		case up == "DATA":
			say("354 go")
			var sb strings.Builder
			for {
				l, err := r.ReadString('\n')
				if err != nil || l == ".\r\n" {
					break
				}
				sb.WriteString(l)
			}
			f.data = sb.String()
			say("250 queued")
		case up == "QUIT":
			f.mu.Unlock()
			say("221 bye")
			return
		default:
			say("250 ok")
		}
		f.mu.Unlock()
	}
}

func TestSMTPSend(t *testing.T) {
	t.Parallel()
	srv := newFakeSMTP(t)
	s, err := NewSMTP(SMTPOptions{Host: "127.0.0.1", Port: srv.port(), Username: "user", Password: "s3cret", From: "HR App <no-reply@example.com>"})
	if err != nil {
		t.Fatal(err)
	}
	err = s.Send(context.Background(), EmailMessage{To: "eve@example.com", Subject: "Leave approved\r\nBcc: evil@example.com", Body: "Line one\n.dot line\nLink: https://x"})
	if err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if !strings.Contains(srv.from, "no-reply@example.com") || len(srv.rcpt) != 1 || !strings.Contains(srv.rcpt[0], "eve@example.com") {
		t.Errorf("envelope from=%q rcpt=%v", srv.from, srv.rcpt)
	}
	if srv.auth == "" {
		t.Error("PLAIN auth was not used")
	}
	if strings.Contains(srv.data, "\r\nBcc:") {
		t.Errorf("header injection through the subject:\n%s", srv.data)
	}
	for _, want := range []string{"Subject:", "To: <eve@example.com>", "Content-Type: text/plain", "Line one", ".dot line", "Link: https://x"} {
		if !strings.Contains(srv.data, want) {
			t.Errorf("message lacks %q:\n%s", want, srv.data)
		}
	}
}

func TestSMTPValidation(t *testing.T) {
	t.Parallel()
	if _, err := NewSMTP(SMTPOptions{Host: "h", Port: 25, From: "not an address"}); err == nil {
		t.Error("bad from accepted")
	}
	if _, err := NewSMTP(SMTPOptions{Host: "", Port: 25, From: "a@b.c"}); err == nil {
		t.Error("empty host accepted")
	}
	s, _ := NewSMTP(SMTPOptions{Host: "127.0.0.1", Port: 1, From: "a@b.c"})
	if err := s.Send(context.Background(), EmailMessage{To: "bad address", Subject: "x", Body: "y"}); err == nil || strings.Contains(err.Error(), strconv.Itoa(1)+"@") {
		t.Errorf("bad recipient = %v", err)
	}
	if err := s.Send(context.Background(), EmailMessage{To: "a@b.c"}); err == nil {
		t.Error("connection refused must be an error")
	}
}
