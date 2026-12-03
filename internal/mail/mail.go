// Package mail sends the site's letters (account confirmation, password reset) through SMTP, or
// writes them as .eml files when no SMTP server is configured (local runs). Letters go through a
// queue: a request never waits for the mail server, and its timing does not tell whether a letter
// was sent at all.
package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Message is a plain-text letter.
type Message struct {
	To      string
	Subject string
	Body    string
}

// Sender delivers one letter.
type Sender interface {
	Send(ctx context.Context, m Message) error
}

// SMTP is a Sender over an SMTP server.
type SMTP struct {
	Host     string
	Port     int
	User     string
	Password string
	From     string
	// TLS is "starttls" (default; required when the server offers it), "tls" (implicit, port 465)
	// or "none" (local test servers such as mailpit).
	TLS     string
	Timeout time.Duration
}

// Send implements Sender.
func (s *SMTP) Send(ctx context.Context, m Message) error {
	timeout := s.Timeout
	if timeout == 0 {
		timeout = 20 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	addr := net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
	var d net.Dialer
	var conn net.Conn
	var err error
	if s.TLS == "tls" {
		conn, err = (&tls.Dialer{NetDialer: &d, Config: &tls.Config{ServerName: s.Host}}).DialContext(ctx, "tcp", addr)
	} else {
		conn, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return err
	}
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	c, err := smtp.NewClient(conn, s.Host)
	if err != nil {
		conn.Close()
		return err
	}
	defer c.Close()
	if s.TLS == "" || s.TLS == "starttls" {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return errors.New("smtp: server does not offer STARTTLS (set tls: none only for a local server)")
		}
		if err := c.StartTLS(&tls.Config{ServerName: s.Host}); err != nil {
			return err
		}
	}
	if s.User != "" {
		if err := c.Auth(smtp.PlainAuth("", s.User, s.Password, s.Host)); err != nil {
			return err
		}
	}
	from, err := mail.ParseAddress(s.From)
	if err != nil {
		return fmt.Errorf("smtp from: %w", err)
	}
	if err := c.Mail(from.Address); err != nil {
		return err
	}
	if err := c.Rcpt(m.To); err != nil {
		return err
	}
	w, err := c.Data()
	if err != nil {
		return err
	}
	if _, err := w.Write(Render(s.From, m, time.Now())); err != nil {
		return err
	}
	if err := w.Close(); err != nil {
		return err
	}
	return c.Quit()
}

// Dir is a Sender that writes each letter to Path/<time>-<random>.eml instead of sending it.
type Dir struct {
	Path string
	From string
}

// Send implements Sender.
func (d *Dir) Send(_ context.Context, m Message) error {
	if err := os.MkdirAll(d.Path, 0o700); err != nil {
		return err
	}
	var rnd [4]byte
	rand.Read(rnd[:])
	name := time.Now().UTC().Format("20060102-150405.000") + "-" + hex.EncodeToString(rnd[:]) + ".eml"
	return os.WriteFile(filepath.Join(d.Path, name), Render(d.From, m, time.Now()), 0o600)
}

// Render builds the RFC 5322 letter: UTF-8 plain text, quoted-printable-free (8bit), CRLF lines.
func Render(from string, m Message, t time.Time) []byte {
	var b bytes.Buffer
	// Header values never carry a line break: no header injection through an address or subject.
	h := func(k, v string) {
		fmt.Fprintf(&b, "%s: %s\r\n", k, strings.NewReplacer("\r", "", "\n", "").Replace(v))
	}
	h("From", encodeAddress(from))
	h("To", m.To)
	h("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	h("Date", t.Format(time.RFC1123Z))
	var id [12]byte
	rand.Read(id[:])
	domain := "localhost"
	if a, err := mail.ParseAddress(from); err == nil {
		if _, d, ok := strings.Cut(a.Address, "@"); ok {
			domain = d
		}
	}
	h("Message-ID", "<"+hex.EncodeToString(id[:])+"@"+domain+">")
	h("MIME-Version", "1.0")
	h("Content-Type", "text/plain; charset=utf-8")
	h("Content-Transfer-Encoding", "8bit")
	b.WriteString("\r\n")
	body := strings.ReplaceAll(strings.ReplaceAll(m.Body, "\r\n", "\n"), "\n", "\r\n")
	// A line of a single dot would end the DATA section early.
	body = strings.ReplaceAll(body, "\r\n.\r\n", "\r\n..\r\n")
	b.WriteString(body)
	if !strings.HasSuffix(body, "\r\n") {
		b.WriteString("\r\n")
	}
	return b.Bytes()
}

func encodeAddress(s string) string {
	a, err := mail.ParseAddress(s)
	if err != nil {
		return s
	}
	return a.String()
}

// Queue sends letters one by one in the background through a Sender.
type Queue struct {
	s       Sender
	ch      chan Message
	onError func(error)
}

// NewQueue makes a queue of up to size letters; onError gets failed sends (the letter is dropped).
func NewQueue(s Sender, size int, onError func(error)) *Queue {
	return &Queue{s: s, ch: make(chan Message, size), onError: onError}
}

// ErrQueueFull is Enqueue when the queue is full.
var ErrQueueFull = errors.New("mail queue is full")

// Enqueue adds a letter without waiting.
func (q *Queue) Enqueue(m Message) error {
	select {
	case q.ch <- m:
		return nil
	default:
		return ErrQueueFull
	}
}

// Run sends queued letters until ctx is done.
func (q *Queue) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case m := <-q.ch:
			if err := q.s.Send(ctx, m); err != nil && q.onError != nil {
				// Server replies often quote the recipient: keep the address out of the log.
				msg := strings.ReplaceAll(err.Error(), m.To, "<recipient>")
				q.onError(fmt.Errorf("mail to %s: %s", maskAddress(m.To), msg))
			}
		}
	}
}

// maskAddress keeps an address out of logs: first letter and the domain.
func maskAddress(a string) string {
	name, domain, ok := strings.Cut(a, "@")
	if !ok || name == "" {
		return "***"
	}
	r, _ := utf8.DecodeRuneInString(name)
	return string(r) + "***@" + domain
}
