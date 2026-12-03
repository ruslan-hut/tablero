package users

import (
	"context"
	"errors"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	tmail "tablero/internal/mail"
	"tablero/internal/state"
)

// outbox captures letters instead of sending them.
type outbox struct {
	mu   sync.Mutex
	msgs []tmail.Message
}

func (o *outbox) Enqueue(m tmail.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.msgs = append(o.msgs, m)
	return nil
}

func (o *outbox) last(t *testing.T) tmail.Message {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.msgs) == 0 {
		t.Fatal("no letter")
	}
	return o.msgs[len(o.msgs)-1]
}

func (o *outbox) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.msgs)
}

var linkRe = regexp.MustCompile(`https?://\S+\?t=([0-9a-f]{64})`)

// Token returns the one-time token of the last letter.
func (o *outbox) token(t *testing.T) string {
	t.Helper()
	m := linkRe.FindStringSubmatch(o.last(t).Body)
	if m == nil {
		t.Fatalf("no link in %q", o.last(t).Body)
	}
	return m[1]
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func newService(t *testing.T) (*Service, *outbox, *clock, *state.DB) {
	t.Helper()
	db, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	box := &outbox{}
	clk := &clock{t: time.Now().UTC().Truncate(time.Second)}
	return New(db, box, Config{PublicURL: "https://example.test", Now: clk.now}), box, clk, db
}

func TestRegisterConfirmLogin(t *testing.T) {
	s, box, clk, db := newService(t)
	ctx := context.Background()
	if err := s.Register(ctx, " Ann@Example.TEST ", "password1", "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	if to := box.last(t).To; to != "ann@example.test" {
		t.Errorf("letter to %q", to)
	}
	confirm := box.token(t)

	// Login before confirmation: an error and a new letter, the old link expires.
	if _, err := s.Login(ctx, "ann@example.test", "password1", "1.1.1.1"); !errors.Is(err, ErrUnconfirmed) {
		t.Fatalf("login before confirm: %v", err)
	}
	fresh := box.token(t)
	if fresh == confirm {
		t.Fatal("same token again")
	}
	if _, err := s.Confirm(ctx, confirm); !errors.Is(err, ErrBadLink) {
		t.Errorf("old link: %v", err)
	}
	u, err := s.Confirm(ctx, fresh)
	if err != nil || !u.Confirmed() {
		t.Fatalf("confirm: %v %+v", err, u)
	}
	if _, err := s.Confirm(ctx, fresh); !errors.Is(err, ErrBadLink) {
		t.Errorf("second use: %v", err)
	}
	if _, err := s.Login(ctx, "ANN@example.test", "password1", "1.1.1.1"); err != nil {
		t.Fatalf("login: %v", err)
	}
	got, _ := db.UserByEmail(ctx, "ann@example.test")
	if got.LastLoginAt.IsZero() {
		t.Error("last_login_at not set")
	}

	// Registering the same email again: same answer, a reminder letter, the password stays.
	n := box.count()
	if err := s.Register(ctx, "ann@example.test", "otherpass1", "1.1.1.2"); err != nil {
		t.Fatalf("register again: %v", err)
	}
	if box.count() != n+1 || !strings.Contains(box.last(t).Body, "уже есть") {
		t.Errorf("no reminder: %+v", box.last(t))
	}
	if _, err := s.Login(ctx, "ann@example.test", "otherpass1", "1.1.1.1"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("password changed by a second registration: %v", err)
	}

	// The confirmation link expires.
	if err := s.Register(ctx, "bob@example.test", "password1", "1.1.1.3"); err != nil {
		t.Fatal(err)
	}
	tok := box.token(t)
	clk.add(ConfirmTTL + time.Second)
	if _, err := s.Confirm(ctx, tok); !errors.Is(err, ErrBadLink) {
		t.Errorf("expired link: %v", err)
	}
}

func TestRegisterValidation(t *testing.T) {
	s, box, _, _ := newService(t)
	ctx := context.Background()
	tests := []struct {
		email, pw string
		want      error
	}{
		{"not-an-email", "password1", ErrBadEmail},
		{"a@b", "password1", ErrBadEmail},
		{"Ann <a@b.test>", "password1", ErrBadEmail},
		{"a@b.test\r\nBcc: x@y.test", "password1", ErrBadEmail},
		{"a@b.test", "short", ErrWeakPassword},
		{"a@b.test", strings.Repeat("x", 73), ErrWeakPassword},
	}
	for _, tt := range tests {
		if err := s.Register(ctx, tt.email, tt.pw, "1.1.1.1"); !errors.Is(err, tt.want) {
			t.Errorf("%q: %v, want %v", tt.email, err, tt.want)
		}
	}
	if box.count() != 0 {
		t.Errorf("%d letters for invalid input", box.count())
	}
	for i := range registerPerIP {
		if err := s.Register(ctx, "u"+string(rune('a'+i))+"@b.test", "password1", "9.9.9.9"); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Register(ctx, "late@b.test", "password1", "9.9.9.9"); !errors.Is(err, ErrTooMany) {
		t.Errorf("over the limit: %v", err)
	}
}

func confirmed(t *testing.T, s *Service, db *state.DB, email, pw string) state.User {
	t.Helper()
	hash, err := HashPassword(pw)
	if err != nil {
		t.Fatal(err)
	}
	u, err := db.CreateUser(context.Background(), state.User{Email: email, PasswordHash: hash, ConfirmedAt: s.now()})
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestLoginLockout(t *testing.T) {
	s, _, clk, db := newService(t)
	ctx := context.Background()
	confirmed(t, s, db, "c@example.test", "password1")
	for i := range loginFails {
		if _, err := s.Login(ctx, "c@example.test", "wrong", "10.0.0."+string(rune('1'+i))); !errors.Is(err, ErrBadCredentials) {
			t.Fatalf("fail %d: %v", i, err)
		}
	}
	if _, err := s.Login(ctx, "c@example.test", "password1", "10.0.1.1"); !errors.Is(err, ErrTooMany) {
		t.Fatalf("locked: %v", err)
	}
	clk.add(loginFailsSpan)
	if _, err := s.Login(ctx, "c@example.test", "password1", "10.0.1.1"); err != nil {
		t.Fatalf("after the lock: %v", err)
	}
	// An unknown email answers like a wrong password.
	if _, err := s.Login(ctx, "nobody@example.test", "password1", "10.0.1.1"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("unknown email: %v", err)
	}
	// So does a disabled user, even with the right password.
	u, _ := db.UserByEmail(ctx, "c@example.test")
	db.SetUserDisabled(ctx, u.ID, true)
	if _, err := s.Login(ctx, "c@example.test", "password1", "10.0.1.1"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("disabled: %v", err)
	}
}

func TestLegacyRehash(t *testing.T) {
	s, _, _, db := newService(t)
	ctx := context.Background()
	u, err := db.CreateUser(ctx, state.User{Email: "wp@example.test", Login: "wpuser", Source: state.SourceWP,
		PasswordHash: "$P$BPBuqsPt4m.gY6MfnlCPzaEI6aIF9U0", ConfirmedAt: s.now()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Login(ctx, "wp@example.test", "secret12", "1.1.1.1"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("wrong password: %v", err)
	}
	if got, _ := db.UserByID(ctx, u.ID); got.PasswordHash != u.PasswordHash {
		t.Fatal("hash replaced after a wrong password")
	}
	if _, err := s.Login(ctx, "wp@example.test", "secret123", "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	got, _ := db.UserByID(ctx, u.ID)
	if !strings.HasPrefix(got.PasswordHash, "$2") {
		t.Fatalf("not rehashed: %.4s", got.PasswordHash)
	}
	if _, err := s.Login(ctx, "wp@example.test", "secret123", "1.1.1.1"); err != nil {
		t.Fatalf("login with bcrypt: %v", err)
	}
}

func TestResetAndSessions(t *testing.T) {
	s, box, clk, db := newService(t)
	ctx := context.Background()
	u := confirmed(t, s, db, "d@example.test", "password1")
	tok1, _ := s.NewSession(ctx, u.ID)
	tok2, _ := s.NewSession(ctx, u.ID)
	if _, _, ok := s.Session(ctx, tok1); !ok {
		t.Fatal("session 1")
	}

	// Reset for an unknown address: no error and no letter.
	if err := s.RequestReset(ctx, "nobody@example.test", "1.1.1.1"); err != nil || box.count() != 0 {
		t.Fatalf("unknown: %v, %d letters", err, box.count())
	}
	if err := s.RequestReset(ctx, "d@example.test", "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	tok := box.token(t)
	if !s.CheckReset(ctx, tok) {
		t.Fatal("check")
	}
	if _, err := s.Reset(ctx, tok, "short", "1.1.1.1"); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("weak: %v", err)
	}
	if !s.CheckReset(ctx, tok) {
		t.Fatal("weak password spent the link")
	}
	if _, err := s.Reset(ctx, tok, "newpassword", "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reset(ctx, tok, "newpassword2", "1.1.1.1"); !errors.Is(err, ErrBadLink) {
		t.Errorf("second use: %v", err)
	}
	for _, tk := range []string{tok1, tok2} {
		if _, _, ok := s.Session(ctx, tk); ok {
			t.Error("session survived the reset")
		}
	}
	if _, err := s.Login(ctx, "d@example.test", "newpassword", "1.1.1.1"); err != nil {
		t.Fatal(err)
	}

	// A password change keeps the current session and closes the others.
	keep, _ := s.NewSession(ctx, u.ID)
	other, _ := s.NewSession(ctx, u.ID)
	cur, hash, _ := s.Session(ctx, keep)
	if err := s.ChangePassword(ctx, cur, hash, "wrong", "another1"); err == nil {
		t.Fatal("wrong old password accepted")
	}
	if err := s.ChangePassword(ctx, cur, hash, "newpassword", "another1"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := s.Session(ctx, keep); !ok {
		t.Error("current session ended")
	}
	if _, _, ok := s.Session(ctx, other); ok {
		t.Error("other session survived")
	}
	// The session expires.
	clk.add(SessionTTL + time.Second)
	if _, _, ok := s.Session(ctx, keep); ok {
		t.Error("expired session works")
	}
	// The reset link expires in an hour.
	s.RequestReset(ctx, "d@example.test", "1.1.1.1")
	tok = box.token(t)
	clk.add(ResetTTL + time.Second)
	if s.CheckReset(ctx, tok) {
		t.Error("expired reset link")
	}
}

func TestMailLimit(t *testing.T) {
	s, box, _, db := newService(t)
	ctx := context.Background()
	confirmed(t, s, db, "e@example.test", "password1")
	for i := range mailPerAddress + 2 {
		s.RequestReset(ctx, "e@example.test", "1.1.1."+string(rune('1'+i)))
	}
	if box.count() != mailPerAddress {
		t.Errorf("%d letters, want %d", box.count(), mailPerAddress)
	}
}

func TestDeleteAccount(t *testing.T) {
	s, _, _, db := newService(t)
	ctx := context.Background()
	u := confirmed(t, s, db, "f@example.test", "password1")
	db.LogDownload(ctx, u.ID, "conf/x.cf", s.now())
	if err := s.DeleteAccount(ctx, u, "wrong"); err == nil {
		t.Fatal("deleted with a wrong password")
	}
	if err := s.DeleteAccount(ctx, u, "password1"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.UserByID(ctx, u.ID); !errors.Is(err, state.ErrNotFound) {
		t.Errorf("user still there: %v", err)
	}
	if dl, _ := db.Downloads(ctx, 0, "", 10); len(dl) != 0 {
		t.Errorf("downloads kept: %v", dl)
	}
}

func TestReviewFixes(t *testing.T) {
	s, box, _, db := newService(t)
	ctx := context.Background()

	// Someone else registered an unconfirmed email: the owner registering again replaces the password.
	if err := s.Register(ctx, "victim@example.test", "attacker1", "6.6.6.6"); err != nil {
		t.Fatal(err)
	}
	if err := s.Register(ctx, "victim@example.test", "owner-pass1", "7.7.7.7"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Confirm(ctx, box.token(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Login(ctx, "victim@example.test", "attacker1", "1.1.1.1"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("attacker's password works: %v", err)
	}
	if _, err := s.Login(ctx, "victim@example.test", "owner-pass1", "1.1.1.1"); err != nil {
		t.Errorf("owner: %v", err)
	}

	// A huge password is rejected before hashing, phpass included.
	db.CreateUser(ctx, state.User{Email: "old@example.test", PasswordHash: "$P$BPBuqsPt4m.gY6MfnlCPzaEI6aIF9U0", ConfirmedAt: s.now()})
	start := time.Now()
	if _, err := s.Login(ctx, "old@example.test", strings.Repeat("x", 1<<20), "1.1.1.2"); !errors.Is(err, ErrBadCredentials) {
		t.Errorf("huge password: %v", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("huge password took %v", d)
	}

	// A reset link sent before a password change does not work after it.
	u := confirmed(t, s, db, "chg@example.test", "password1")
	s.RequestReset(ctx, "chg@example.test", "1.1.1.3")
	tok := box.token(t)
	if err := s.ChangePassword(ctx, u, "", "password1", "password2"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Reset(ctx, tok, "password3", "1.1.1.3"); !errors.Is(err, ErrBadLink) {
		t.Errorf("old reset link after a change: %v", err)
	}

	// Rehashing does not overwrite a password changed in the meantime.
	wp, _ := db.CreateUser(ctx, state.User{Email: "race@example.test", PasswordHash: "$P$BPBuqsPt4m.gY6MfnlCPzaEI6aIF9U0", ConfirmedAt: s.now()})
	db.SetUserPassword(ctx, wp.ID, "$2a$newer", "")
	if err := db.RehashUserPassword(ctx, wp.ID, "$P$BPBuqsPt4m.gY6MfnlCPzaEI6aIF9U0", "$2a$older"); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.UserByID(ctx, wp.ID); got.PasswordHash != "$2a$newer" {
		t.Errorf("rehash overwrote a newer hash: %s", got.PasswordHash)
	}

	// Guessing the current password in the account page hits the same lockout as login.
	cur, _ := db.UserByEmail(ctx, "chg@example.test")
	for range loginFails {
		s.DeleteAccount(ctx, cur, "wrong")
	}
	if err := s.DeleteAccount(ctx, cur, "password2"); !errors.Is(err, ErrTooMany) {
		t.Errorf("guessing in the account: %v", err)
	}

	// A disabled user's link neither confirms nor gets used up.
	if err := s.Register(ctx, "off@example.test", "password1", "1.1.1.4"); err != nil {
		t.Fatal(err)
	}
	off, _ := db.UserByEmail(ctx, "off@example.test")
	db.SetUserDisabled(ctx, off.ID, true)
	if _, err := s.Confirm(ctx, box.token(t)); !errors.Is(err, ErrBadLink) {
		t.Errorf("disabled confirm: %v", err)
	}
	if got, _ := db.UserByID(ctx, off.ID); got.Confirmed() {
		t.Error("disabled account got confirmed")
	}
}

func TestClientKey(t *testing.T) {
	for in, want := range map[string]string{
		"1.2.3.4":                 "1.2.3.4",
		"2001:db8:1:2:aaaa::1":    "2001:db8:1:2::/64",
		"2001:db8:1:2:bbbb::9999": "2001:db8:1:2::/64",
		"garbage":                 "garbage",
	} {
		if got := clientKey(in); got != want {
			t.Errorf("%s: %s, want %s", in, got, want)
		}
	}
}

func TestClientBehindProxy(t *testing.T) {
	s, _, _, _ := newService(t)
	trust := NewWeb(s, WebConfig{PublicURL: "https://example.test", Key: []byte("k"), TrustProxy: true})
	plain := NewWeb(s, WebConfig{PublicURL: "https://example.test", Key: []byte("k")})
	tests := []struct {
		name   string
		w      *Web
		remote string
		xff    string
		want   string
	}{
		{"nginx on loopback", trust, "127.0.0.1:5000", "10.0.0.1, 203.0.113.7", "203.0.113.7"},
		{"nginx on ::1", trust, "[::1]:5000", "203.0.113.8", "203.0.113.8"},
		{"direct client cannot spoof", trust, "198.51.100.1:5000", "203.0.113.7", "198.51.100.1"},
		{"no header", trust, "127.0.0.1:5000", "", "127.0.0.1"},
		{"trust off", plain, "127.0.0.1:5000", "203.0.113.7", "127.0.0.1"},
	}
	for _, tt := range tests {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tt.remote
		if tt.xff != "" {
			r.Header.Set("X-Forwarded-For", tt.xff)
		}
		if got := tt.w.Client(r); got != tt.want {
			t.Errorf("%s: %s, want %s", tt.name, got, tt.want)
		}
	}
}
