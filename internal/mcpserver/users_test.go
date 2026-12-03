package mcpserver

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	tmail "tablero/internal/mail"
	"tablero/internal/state"
)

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

func TestUserTools(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	wp, _ := e.db.CreateUser(ctx, state.User{Email: "wp@example.test", Login: "wpuser", Source: state.SourceWP, PasswordHash: "x",
		ConfirmedAt: now.AddDate(-5, 0, 0), AccessUntil: now.AddDate(0, -1, 0)})
	site, _ := e.db.CreateUser(ctx, state.User{Email: "new@example.test", PasswordHash: "x"})
	e.db.LogDownload(ctx, wp.ID, "conf/1Cv8_5.cf", now)

	access := func(t *testing.T, filter string) int {
		t.Helper()
		out, msg := e.call(t, "list_users", map[string]any{"access": filter})
		if msg != "" {
			t.Fatal(msg)
		}
		return len(out["users"].([]any))
	}
	if n := access(t, "expired"); n != 1 {
		t.Errorf("expired %d", n)
	}
	if n := access(t, "none"); n != 1 {
		t.Errorf("none %d", n)
	}

	tests := []struct {
		name, tool string
		args       map[string]any
		wantErr    string
		check      func(t *testing.T, out map[string]any)
	}{
		{"get by email", "get_user", map[string]any{"user": "WP@example.test"}, "", func(t *testing.T, out map[string]any) {
			if out["user"].(map[string]any)["access"] != "expired" || len(out["downloads"].([]any)) != 1 {
				t.Errorf("%v", out)
			}
		}},
		{"get unknown", "get_user", map[string]any{"user": "nobody@example.test"}, "no user", nil},
		{"grant in the past", "grant_access", map[string]any{"user": "wp@example.test", "until": "2026-01-01"}, "in the past", nil},
		{"grant bad date", "grant_access", map[string]any{"user": "wp@example.test", "until": "31.12.2026"}, "YYYY-MM-DD", nil},
		{"grant", "grant_access", map[string]any{"user": "wp@example.test", "until": "2027-03-31"}, "", func(t *testing.T, out map[string]any) {
			u := out["user"].(map[string]any)
			if u["access"] != "active" || !strings.HasPrefix(u["access_until"].(string), "2027-03-31T23:59:59") {
				t.Errorf("%v", u)
			}
		}},
		{"revoke", "revoke_access", map[string]any{"user": "wp@example.test"}, "", func(t *testing.T, out map[string]any) {
			if out["user"].(map[string]any)["access"] != "expired" {
				t.Errorf("%v", out)
			}
		}},
		{"revoke again", "revoke_access", map[string]any{"user": "wp@example.test"}, "no active access", nil},
		{"resend to confirmed", "resend_confirmation", map[string]any{"user": "wp@example.test"}, "уже подтверждён", nil},
		{"resend", "resend_confirmation", map[string]any{"user": "new@example.test"}, "", func(t *testing.T, _ map[string]any) {
			if len(e.box.msgs) != 1 || e.box.msgs[0].To != "new@example.test" {
				t.Errorf("letters %v", e.box.msgs)
			}
		}},
		{"disable", "disable_user", map[string]any{"user": "new@example.test"}, "", nil},
		{"disable again", "disable_user", map[string]any{"user": "new@example.test"}, "already", nil},
		{"enable", "enable_user", map[string]any{"user": "new@example.test"}, "", nil},
		{"downloads", "downloads_log", map[string]any{"file": "conf/1Cv8_5.cf"}, "", func(t *testing.T, out map[string]any) {
			if len(out["downloads"].([]any)) != 1 {
				t.Errorf("%v", out)
			}
		}},
		{"delete without confirm", "delete_user", map[string]any{"user": "new@example.test", "confirm": "x"}, "confirm", nil},
		{"delete", "delete_user", map[string]any{"user": "new@example.test", "confirm": "NEW@example.test"}, "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, msg := e.call(t, tt.tool, tt.args)
			if tt.wantErr != "" {
				if !strings.Contains(msg, tt.wantErr) {
					t.Fatalf("error %q, want %q", msg, tt.wantErr)
				}
				return
			}
			if msg != "" {
				t.Fatal(msg)
			}
			if tt.check != nil {
				tt.check(t, out)
			}
		})
	}
	if _, err := e.db.UserByID(ctx, site.ID); err == nil {
		t.Error("user not deleted")
	}
	log, _ := e.db.AuditLog(ctx, "", "", 100)
	tools := map[string]bool{}
	for _, a := range log {
		tools[a.Tool] = true
	}
	for _, want := range []string{"grant_access", "revoke_access", "disable_user", "enable_user", "delete_user", "resend_confirmation"} {
		if !tools[want] {
			t.Errorf("no audit entry for %s", want)
		}
	}
}
