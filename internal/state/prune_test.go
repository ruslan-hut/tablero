package state

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestPrune(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 22, 12, 30, 0, 0, time.UTC)
	hour := func(d time.Duration) string { return now.Add(-d).Format("2006-01-02T15") }
	day := func(d time.Duration) string { return now.Add(-d).Format(time.DateOnly) }
	tests := []struct {
		name  string
		setup func(t *testing.T, d *DB)
		count string
		want  int
	}{
		{"req_stats inside", func(t *testing.T, d *DB) {
			must(t, d.AddStats(ctx, []ReqAgg{{Hour: hour(StatsRetention), Section: "a", Status: 200, Count: 1}}, nil))
		}, `SELECT COUNT(*) FROM req_stats`, 1},
		{"req_stats outside", func(t *testing.T, d *DB) {
			must(t, d.AddStats(ctx, []ReqAgg{{Hour: hour(StatsRetention + time.Hour), Section: "a", Status: 200, Count: 1}}, nil))
		}, `SELECT COUNT(*) FROM req_stats`, 0},
		{"not_found inside", func(t *testing.T, d *DB) {
			must(t, d.AddStats(ctx, nil, []NotFoundAgg{{Day: day(StatsRetention), Path: "/x", Count: 1}}))
		}, `SELECT COUNT(*) FROM not_found`, 1},
		{"not_found outside", func(t *testing.T, d *DB) {
			must(t, d.AddStats(ctx, nil, []NotFoundAgg{{Day: day(StatsRetention + 24*time.Hour), Path: "/x", Count: 1}}))
		}, `SELECT COUNT(*) FROM not_found`, 0},
		{"audit inside", func(t *testing.T, d *DB) {
			must(t, d.Audit(ctx, AuditEntry{At: now.Add(-AuditRetention + time.Second), Admin: "a", Tool: "t"}))
		}, `SELECT COUNT(*) FROM audit`, 1},
		{"audit outside", func(t *testing.T, d *DB) {
			must(t, d.Audit(ctx, AuditEntry{At: now.Add(-AuditRetention - time.Second), Admin: "a", Tool: "t"}))
		}, `SELECT COUNT(*) FROM audit`, 0},
		{"session expired inside", func(t *testing.T, d *DB) {
			session(t, d, "c", now.Add(-SessionRetention+time.Second), false)
		}, `SELECT COUNT(*) FROM sessions`, 1},
		{"session expired outside", func(t *testing.T, d *DB) {
			session(t, d, "c", now.Add(-SessionRetention-time.Second), false)
		}, `SELECT COUNT(*) FROM sessions`, 0},
		{"session revoked inside", func(t *testing.T, d *DB) {
			session(t, d, "c", now.Add(-SessionRetention+time.Second), true)
		}, `SELECT COUNT(*) FROM sessions`, 1},
		{"session revoked outside, expires later", func(t *testing.T, d *DB) {
			session(t, d, "c", now.Add(-SessionRetention-time.Second), true)
			_, err := d.db.Exec(`UPDATE sessions SET expires_at=?`, unix(now.Add(time.Hour)))
			must(t, err)
		}, `SELECT COUNT(*) FROM sessions`, 0},
		{"session live", func(t *testing.T, d *DB) {
			session(t, d, "c", now.Add(time.Hour), false)
		}, `SELECT COUNT(*) FROM sessions`, 1},
		{"client unused inside", func(t *testing.T, d *DB) {
			must(t, d.SaveClient(ctx, Client{ID: "c", RedirectURIs: []string{}, CreatedAt: now.Add(-UnusedClientAge + time.Second)}))
		}, `SELECT COUNT(*) FROM oauth_clients`, 1},
		{"client unused outside", func(t *testing.T, d *DB) {
			must(t, d.SaveClient(ctx, Client{ID: "c", RedirectURIs: []string{}, CreatedAt: now.Add(-UnusedClientAge - time.Second)}))
		}, `SELECT COUNT(*) FROM oauth_clients`, 0},
		{"client old with live session", func(t *testing.T, d *DB) {
			must(t, d.SaveClient(ctx, Client{ID: "c", RedirectURIs: []string{}, CreatedAt: now.Add(-400 * 24 * time.Hour)}))
			session(t, d, "c", now.Add(time.Hour), false)
		}, `SELECT COUNT(*) FROM oauth_clients`, 1},
		{"client old with dead session pruned", func(t *testing.T, d *DB) {
			must(t, d.SaveClient(ctx, Client{ID: "c", RedirectURIs: []string{}, CreatedAt: now.Add(-400 * 24 * time.Hour)}))
			session(t, d, "c", now.Add(-SessionRetention-time.Second), false)
		}, `SELECT COUNT(*) FROM oauth_clients`, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := openTest(t)
			tt.setup(t, d)
			if _, err := d.Prune(ctx, now); err != nil {
				t.Fatal(err)
			}
			var n int
			must(t, d.db.QueryRow(tt.count).Scan(&n))
			if n != tt.want {
				t.Errorf("rows left %d, want %d", n, tt.want)
			}
		})
	}
}

func TestPurgeUnusedClients(t *testing.T) {
	ctx := context.Background()
	d := openTest(t)
	now := time.Now().UTC()
	for _, c := range []Client{
		{ID: "old-unused", CreatedAt: now.Add(-48 * time.Hour)},
		{ID: "old-used", CreatedAt: now.Add(-48 * time.Hour)},
		{ID: "new-unused", CreatedAt: now},
	} {
		c.RedirectURIs = []string{}
		must(t, d.SaveClient(ctx, c))
	}
	session(t, d, "old-used", now.Add(time.Hour), false)
	n, err := d.PurgeUnusedClients(ctx, now.Add(-UnusedClientAge))
	must(t, err)
	if n != 1 {
		t.Errorf("purged %d, want 1", n)
	}
	if left, _ := d.CountClients(ctx); left != 2 {
		t.Errorf("clients left %d, want 2", left)
	}
	if _, err := d.Client(ctx, "old-unused"); err != ErrNotFound {
		t.Errorf("old-unused: %v, want ErrNotFound", err)
	}
}

func openTest(t *testing.T) *DB {
	t.Helper()
	d, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	must(t, d.CreateAdmin(context.Background(), "admin", "", "hash"))
	return d
}

var sessionSeq int

// session stores a session of client that expires (or, if revoked, was revoked) at t0.
func session(t *testing.T, d *DB, client string, t0 time.Time, revoked bool) {
	t.Helper()
	sessionSeq++
	id := fmt.Sprintf("s%d", sessionSeq)
	must(t, d.CreateSession(context.Background(), Session{ID: id, Admin: "admin", ClientID: client,
		CreatedAt: t0.Add(-time.Hour), ExpiresAt: t0}, id))
	if revoked {
		_, err := d.db.Exec(`UPDATE sessions SET revoked_at=? WHERE id=?`, unix(t0), id)
		must(t, err)
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestPruneUsers(t *testing.T) {
	d, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	ctx := context.Background()
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	u, err := d.CreateUser(ctx, User{Email: "p@example.test", PasswordHash: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.CreateUser(ctx, User{Email: "P@EXAMPLE.test", PasswordHash: "x"}); err != ErrEmailTaken {
		t.Fatalf("same email, other case: %v", err)
	}
	for _, s := range []UserSession{
		{Hash: "live", UserID: u.ID, CreatedAt: now, LastUsed: now, ExpiresAt: now.Add(time.Hour)},
		{Hash: "dead", UserID: u.ID, CreatedAt: now, LastUsed: now, ExpiresAt: now.Add(-time.Second)},
	} {
		if err := d.CreateUserSession(ctx, s); err != nil {
			t.Fatal(err)
		}
	}
	d.CreateUserToken(ctx, u.ID, TokenReset, "old", now.Add(-TokenRetention-time.Hour), now.Add(-TokenRetention-time.Minute))
	d.CreateUserToken(ctx, u.ID, TokenConfirm, "fresh", now, now.Add(time.Hour))
	d.LogDownload(ctx, u.ID, "old.cf", now.Add(-DownloadRetention-time.Second))
	d.LogDownload(ctx, u.ID, "new.cf", now.Add(-DownloadRetention+time.Second))

	d.CreateUser(ctx, User{Email: "stale@example.test", PasswordHash: "x", CreatedAt: now.Add(-UnconfirmedRetention - time.Hour)})
	d.CreateUser(ctx, User{Email: "recent@example.test", PasswordHash: "x", CreatedAt: now.Add(-time.Hour)})
	d.CreateUser(ctx, User{Email: "oldok@example.test", PasswordHash: "x", CreatedAt: now.AddDate(-5, 0, 0), ConfirmedAt: now.AddDate(-5, 0, 0)})
	r, err := d.Prune(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	if r.Unconfirmed != 1 {
		t.Errorf("unconfirmed pruned %d, want 1 (stale)", r.Unconfirmed)
	}
	for _, e := range []string{"recent@example.test", "oldok@example.test"} {
		if _, err := d.UserByEmail(ctx, e); err != nil {
			t.Errorf("%s pruned: %v", e, err)
		}
	}
	if r.UserSessions != 1 || r.UserTokens != 1 || r.Downloads != 1 {
		t.Errorf("pruned %+v", r)
	}
	if _, _, err := d.UserSessionByHash(ctx, "live", now); err != nil {
		t.Errorf("live session: %v", err)
	}
	if id, err := d.UseUserToken(ctx, TokenConfirm, "fresh", now); err != nil || id != u.ID {
		t.Errorf("fresh token: %d %v", id, err)
	}
	if dl, _ := d.Downloads(ctx, 0, "", 10); len(dl) != 1 || dl[0].File != "new.cf" {
		t.Errorf("downloads %v", dl)
	}
	// The key is created once and never changes afterwards.
	k1, _ := d.Key(ctx, "forms", 32)
	k2, _ := d.Key(ctx, "forms", 32)
	if len(k1) != 32 || string(k1) != string(k2) {
		t.Error("key changed")
	}
}
