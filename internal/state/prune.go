package state

import (
	"context"
	"fmt"
	"time"
)

// Retention of the server's own data; Prune deletes what is older.
const (
	// StatsRetention is how long req_stats and not_found rows are kept.
	StatsRetention = 90 * 24 * time.Hour
	// AuditRetention is how long audit entries are kept.
	AuditRetention = 365 * 24 * time.Hour
	// SessionRetention is how long a session is kept after it expired or was revoked. Its prev_hash
	// only matters for replay detection while the session is live, so a dead one is safe to drop.
	SessionRetention = 30 * 24 * time.Hour
	// UnusedClientAge is the age after which an OAuth client without any session is deleted: a
	// registration that never completed a sign-in, or whose sessions were all pruned.
	UnusedClientAge = 24 * time.Hour
	// DownloadRetention is how long the log of protected downloads is kept, as the statistics.
	DownloadRetention = StatsRetention
	// TokenRetention is how long a spent or expired one-time link is kept.
	TokenRetention = 7 * 24 * time.Hour
	// UnconfirmedRetention is how long a registration without a confirmed email is kept.
	UnconfirmedRetention = 30 * 24 * time.Hour
)

// PruneResult counts the rows Prune deleted per table.
type PruneResult struct {
	ReqStats int64
	NotFound int64
	Audit    int64
	Sessions int64
	Clients  int64
	// UserSessions, UserTokens and Downloads are the site users' expired sessions, old one-time
	// links and downloads past DownloadRetention.
	UserSessions int64
	UserTokens   int64
	Downloads    int64
	Unconfirmed  int64
}

// Prune deletes rows past their retention as of now. Sessions go before clients, so a client whose
// sessions were all pruned is then removed as unused.
func (d *DB) Prune(ctx context.Context, now time.Time) (PruneResult, error) {
	var r PruneResult
	now = now.UTC()
	stats := now.Add(-StatsRetention)
	steps := []struct {
		name string
		n    *int64
		q    string
		arg  any
	}{
		{"req_stats", &r.ReqStats, `DELETE FROM req_stats WHERE hour < ?`, stats.Format("2006-01-02T15")},
		{"not_found", &r.NotFound, `DELETE FROM not_found WHERE day < ?`, stats.Format(time.DateOnly)},
		{"audit", &r.Audit, `DELETE FROM audit WHERE at < ?`, unix(now.Add(-AuditRetention))},
		{"sessions", &r.Sessions, `DELETE FROM sessions WHERE expires_at < ?1 OR (revoked_at IS NOT NULL AND revoked_at < ?1)`,
			unix(now.Add(-SessionRetention))},
		{"user_sessions", &r.UserSessions, `DELETE FROM user_sessions WHERE expires_at < ?`, unix(now)},
		{"user_tokens", &r.UserTokens, `DELETE FROM user_tokens WHERE expires_at < ?1 OR used_at < ?1`, unix(now.Add(-TokenRetention))},
		{"downloads", &r.Downloads, `DELETE FROM downloads WHERE at < ?`, unix(now.Add(-DownloadRetention))},
		{"unconfirmed users", &r.Unconfirmed, `DELETE FROM users WHERE confirmed_at IS NULL AND created_at < ?`,
			unix(now.Add(-UnconfirmedRetention))},
	}
	for _, s := range steps {
		res, err := d.db.ExecContext(ctx, s.q, s.arg)
		if err != nil {
			return r, fmt.Errorf("prune %s: %w", s.name, err)
		}
		*s.n, _ = res.RowsAffected()
	}
	n, err := d.PurgeUnusedClients(ctx, now.Add(-UnusedClientAge))
	if err != nil {
		return r, fmt.Errorf("prune oauth_clients: %w", err)
	}
	r.Clients = n
	return r, nil
}

// RunPrune calls Prune at once and then every interval until ctx is done; errors go to onError.
func (d *DB) RunPrune(ctx context.Context, every time.Duration, onError func(error)) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if _, err := d.Prune(ctx, time.Now()); err != nil && ctx.Err() == nil {
			onError(err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// CountClients counts registered OAuth clients.
func (d *DB) CountClients(ctx context.Context) (int, error) {
	var n int
	err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM oauth_clients`).Scan(&n)
	return n, err
}

// PurgeUnusedClients deletes clients created before t that have no sessions at all.
func (d *DB) PurgeUnusedClients(ctx context.Context, before time.Time) (int64, error) {
	res, err := d.db.ExecContext(ctx, `DELETE FROM oauth_clients WHERE created_at < ?
		AND NOT EXISTS (SELECT 1 FROM sessions s WHERE s.client_id = oauth_clients.id)`, unix(before))
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
