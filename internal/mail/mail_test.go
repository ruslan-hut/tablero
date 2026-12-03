package mail

import (
	"bufio"
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRender(t *testing.T) {
	b := string(Render("Site <noreply@example.test>", Message{
		To: "a@example.test\r\nBcc: evil@example.test", Subject: "Тема\r\nX-Evil: 1", Body: "строка\n.\nконец",
	}, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)))
	head, body, _ := strings.Cut(b, "\r\n\r\n")
	for _, line := range strings.Split(head, "\r\n") {
		if strings.HasPrefix(line, "Bcc:") || strings.HasPrefix(line, "X-Evil:") {
			t.Errorf("injected header %q", line)
		}
	}
	for _, want := range []string{"From: \"Site\" <noreply@example.test>", "Content-Type: text/plain; charset=utf-8", "Subject: =?utf-8?q?"} {
		if !strings.Contains(head, want) {
			t.Errorf("no %q in %q", want, head)
		}
	}
	if body != "строка\r\n..\r\nконец\r\n" {
		t.Errorf("body %q", body)
	}
}

func TestDir(t *testing.T) {
	dir := t.TempDir()
	d := &Dir{Path: filepath.Join(dir, "mail"), From: "noreply@example.test"}
	if err := d.Send(context.Background(), Message{To: "a@example.test", Subject: "s", Body: "b"}); err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(dir, "mail", "*.eml"))
	if len(files) != 1 {
		t.Fatalf("%d files", len(files))
	}
	if b, _ := os.ReadFile(files[0]); !strings.Contains(string(b), "To: a@example.test") {
		t.Errorf("%q", b)
	}
}

// fakeSMTP accepts one letter without TLS and returns what came after DATA.
func fakeSMTP(t *testing.T) (addr string, got <-chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ch := make(chan string, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		r := bufio.NewReader(c)
		say := func(s string) { c.Write([]byte(s + "\r\n")) }
		say("220 fake")
		var data strings.Builder
		inData := false
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if inData {
				if line == ".\r\n" {
					inData = false
					ch <- data.String()
					say("250 ok")
					continue
				}
				data.WriteString(line)
				continue
			}
			switch cmd := strings.ToUpper(strings.TrimSpace(line)); {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				say("250 fake")
			case strings.HasPrefix(cmd, "DATA"):
				inData = true
				say("354 go")
			case strings.HasPrefix(cmd, "QUIT"):
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	return ln.Addr().String(), ch
}

func TestSMTP(t *testing.T) {
	addr, got := fakeSMTP(t)
	host, port, _ := net.SplitHostPort(addr)
	var p int
	for _, c := range port {
		p = p*10 + int(c-'0')
	}
	s := &SMTP{Host: host, Port: p, From: "noreply@example.test", TLS: "none", Timeout: 5 * time.Second}
	if err := s.Send(context.Background(), Message{To: "a@example.test", Subject: "Привет", Body: "текст"}); err != nil {
		t.Fatal(err)
	}
	select {
	case d := <-got:
		if !strings.Contains(d, "To: a@example.test") || !strings.Contains(d, "текст") {
			t.Errorf("data %q", d)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no letter")
	}

	// starttls without server support is an error: the letter is never sent in plain text.
	addr2, _ := fakeSMTP(t)
	h2, p2, _ := net.SplitHostPort(addr2)
	var n2 int
	for _, c := range p2 {
		n2 = n2*10 + int(c-'0')
	}
	s2 := &SMTP{Host: h2, Port: n2, From: "noreply@example.test", Timeout: 5 * time.Second}
	if err := s2.Send(context.Background(), Message{To: "a@example.test", Subject: "s", Body: "b"}); err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Errorf("plain text without STARTTLS: %v", err)
	}
}

func TestQueue(t *testing.T) {
	q := NewQueue(&Dir{Path: t.TempDir()}, 1, nil)
	if err := q.Enqueue(Message{To: "a@example.test"}); err != nil {
		t.Fatal(err)
	}
	if err := q.Enqueue(Message{To: "b@example.test"}); err != ErrQueueFull {
		t.Errorf("full queue: %v", err)
	}
	if got := maskAddress("someone@example.test"); got != "s***@example.test" {
		t.Errorf("mask %q", got)
	}
}
