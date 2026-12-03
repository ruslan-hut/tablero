// Package state is the server's own data in SQLite (data volume, not git): admins, OAuth clients
// and sessions, the audit log, request and 404 statistics, errors, site users with their sessions,
// one-time links and protected downloads.
package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

// ErrNotFound is a missing admin, client or session.
var ErrNotFound = errors.New("not found")

// DB wraps the SQLite database.
type DB struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS admins (
	login TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	password_hash TEXT NOT NULL,
	disabled INTEGER NOT NULL DEFAULT 0,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS oauth_clients (
	id TEXT PRIMARY KEY,
	name TEXT NOT NULL DEFAULT '',
	redirect_uris TEXT NOT NULL,
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	admin TEXT NOT NULL REFERENCES admins(login),
	client_id TEXT NOT NULL,
	refresh_hash TEXT NOT NULL UNIQUE,
	prev_hash TEXT NOT NULL DEFAULT '',
	created_at INTEGER NOT NULL,
	last_used_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	revoked_at INTEGER
);
CREATE INDEX IF NOT EXISTS sessions_admin ON sessions(admin);
CREATE TABLE IF NOT EXISTS audit (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	at INTEGER NOT NULL,
	admin TEXT NOT NULL,
	client TEXT NOT NULL DEFAULT '',
	tool TEXT NOT NULL,
	object TEXT NOT NULL DEFAULT '',
	commit_hash TEXT NOT NULL DEFAULT '',
	error TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS req_stats (
	hour TEXT NOT NULL,
	section TEXT NOT NULL,
	status INTEGER NOT NULL,
	count INTEGER NOT NULL,
	total_ms INTEGER NOT NULL,
	max_ms INTEGER NOT NULL,
	PRIMARY KEY (hour, section, status)
);
CREATE TABLE IF NOT EXISTS not_found (
	day TEXT NOT NULL,
	path TEXT NOT NULL,
	referer TEXT NOT NULL,
	count INTEGER NOT NULL,
	PRIMARY KEY (day, path, referer)
);
CREATE TABLE IF NOT EXISTS errors (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	at INTEGER NOT NULL,
	source TEXT NOT NULL,
	message TEXT NOT NULL
);
`

// Open opens (and creates) dataDir/tablero.db.
func Open(dataDir string) (*DB, error) {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return nil, err
	}
	dsn := "file:" + filepath.Join(dataDir, "tablero.db") +
		"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema + usersSchema); err != nil {
		db.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	// Databases created before prev_hash existed.
	if _, err := db.Exec(`ALTER TABLE sessions ADD COLUMN prev_hash TEXT NOT NULL DEFAULT ''`); err != nil &&
		!strings.Contains(err.Error(), "duplicate column") {
		db.Close()
		return nil, fmt.Errorf("migrate sessions: %w", err)
	}
	return &DB{db: db}, nil
}

// Close closes the database.
func (d *DB) Close() error { return d.db.Close() }

func unix(t time.Time) int64 { return t.Unix() }

func fromUnix(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0).UTC()
}

// --- admins ---

// Admin is a person allowed to sign in to /oauth/authorize.
type Admin struct {
	Login        string    `json:"login"`
	Name         string    `json:"name,omitempty"`
	PasswordHash string    `json:"-"`
	Disabled     bool      `json:"disabled"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// CreateAdmin adds an admin; an existing login is an error.
func (d *DB) CreateAdmin(ctx context.Context, login, name, hash string) error {
	now := unix(time.Now())
	_, err := d.db.ExecContext(ctx, `INSERT INTO admins(login, name, password_hash, created_at, updated_at) VALUES(?,?,?,?,?)`,
		login, name, hash, now, now)
	if err != nil {
		if _, gerr := d.Admin(ctx, login); gerr == nil {
			return fmt.Errorf("admin %s already exists", login)
		}
		return err
	}
	return nil
}

// Admin returns one admin.
func (d *DB) Admin(ctx context.Context, login string) (Admin, error) {
	var a Admin
	var dis int
	var c, u int64
	err := d.db.QueryRowContext(ctx, `SELECT login, name, password_hash, disabled, created_at, updated_at FROM admins WHERE login=?`, login).
		Scan(&a.Login, &a.Name, &a.PasswordHash, &dis, &c, &u)
	if errors.Is(err, sql.ErrNoRows) {
		return Admin{}, ErrNotFound
	}
	a.Disabled, a.CreatedAt, a.UpdatedAt = dis != 0, fromUnix(c), fromUnix(u)
	return a, err
}

// Admins lists all admins by login.
func (d *DB) Admins(ctx context.Context) ([]Admin, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT login, name, disabled, created_at, updated_at FROM admins ORDER BY login`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Admin{}
	for rows.Next() {
		var a Admin
		var dis int
		var c, u int64
		if err := rows.Scan(&a.Login, &a.Name, &dis, &c, &u); err != nil {
			return nil, err
		}
		a.Disabled, a.CreatedAt, a.UpdatedAt = dis != 0, fromUnix(c), fromUnix(u)
		out = append(out, a)
	}
	return out, rows.Err()
}

// ActiveAdmins counts admins that are not disabled.
func (d *DB) ActiveAdmins(ctx context.Context) (int, error) {
	var n int
	err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM admins WHERE disabled=0`).Scan(&n)
	return n, err
}

// SetPassword replaces the password hash and revokes the admin's sessions: a new password is
// usually the answer to a leak.
func (d *DB) SetPassword(ctx context.Context, login, hash string) error {
	if err := d.exec1(ctx, `UPDATE admins SET password_hash=?, updated_at=? WHERE login=?`, hash, unix(time.Now()), login); err != nil {
		return err
	}
	_, err := d.db.ExecContext(ctx, `UPDATE sessions SET revoked_at=? WHERE admin=? AND revoked_at IS NULL`, unix(time.Now()), login)
	return err
}

// SetDisabled disables or re-enables an admin; disabling revokes the admin's sessions.
func (d *DB) SetDisabled(ctx context.Context, login string, disabled bool) error {
	v := 0
	if disabled {
		v = 1
	}
	if err := d.exec1(ctx, `UPDATE admins SET disabled=?, updated_at=? WHERE login=?`, v, unix(time.Now()), login); err != nil {
		return err
	}
	if disabled {
		_, err := d.db.ExecContext(ctx, `UPDATE sessions SET revoked_at=? WHERE admin=? AND revoked_at IS NULL`, unix(time.Now()), login)
		return err
	}
	return nil
}

func (d *DB) exec1(ctx context.Context, q string, args ...any) error {
	res, err := d.db.ExecContext(ctx, q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// --- OAuth clients ---

// Client is a dynamically registered public OAuth client.
type Client struct {
	ID           string
	Name         string
	RedirectURIs []string
	CreatedAt    time.Time
}

// SaveClient stores a new client.
func (d *DB) SaveClient(ctx context.Context, c Client) error {
	uris, _ := json.Marshal(c.RedirectURIs)
	_, err := d.db.ExecContext(ctx, `INSERT INTO oauth_clients(id, name, redirect_uris, created_at) VALUES(?,?,?,?)`,
		c.ID, c.Name, string(uris), unix(c.CreatedAt))
	return err
}

// Client returns a registered client.
func (d *DB) Client(ctx context.Context, id string) (Client, error) {
	var c Client
	var uris string
	var at int64
	err := d.db.QueryRowContext(ctx, `SELECT id, name, redirect_uris, created_at FROM oauth_clients WHERE id=?`, id).
		Scan(&c.ID, &c.Name, &uris, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return Client{}, ErrNotFound
	}
	if err != nil {
		return Client{}, err
	}
	c.CreatedAt = fromUnix(at)
	return c, json.Unmarshal([]byte(uris), &c.RedirectURIs)
}

// --- sessions ---

// Session is one sign-in of an admin through a client: the refresh token's lifetime. Access
// tokens carry its id and stop working once it is revoked.
type Session struct {
	ID         string    `json:"id"`
	Admin      string    `json:"admin"`
	ClientID   string    `json:"client_id"`
	ClientName string    `json:"client_name,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	RevokedAt  time.Time `json:"revoked_at,omitzero"`
}

// Active reports whether the session can still be used at t.
func (s Session) Active(t time.Time) bool { return s.RevokedAt.IsZero() && t.Before(s.ExpiresAt) }

// CreateSession stores a session with the hash of its first refresh token.
func (d *DB) CreateSession(ctx context.Context, s Session, refreshHash string) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO sessions(id, admin, client_id, refresh_hash, created_at, last_used_at, expires_at) VALUES(?,?,?,?,?,?,?)`,
		s.ID, s.Admin, s.ClientID, refreshHash, unix(s.CreatedAt), unix(s.CreatedAt), unix(s.ExpiresAt))
	return err
}

const sessionCols = `s.id, s.admin, s.client_id, COALESCE(c.name, ''), s.created_at, s.last_used_at, s.expires_at, COALESCE(s.revoked_at, 0)`

func scanSession(sc interface{ Scan(...any) error }) (Session, error) {
	var s Session
	var c, u, e, r int64
	if err := sc.Scan(&s.ID, &s.Admin, &s.ClientID, &s.ClientName, &c, &u, &e, &r); err != nil {
		return Session{}, err
	}
	s.CreatedAt, s.LastUsedAt, s.ExpiresAt, s.RevokedAt = fromUnix(c), fromUnix(u), fromUnix(e), fromUnix(r)
	return s, nil
}

// Session returns a session by id.
func (d *DB) Session(ctx context.Context, id string) (Session, error) {
	s, err := scanSession(d.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions s LEFT JOIN oauth_clients c ON c.id=s.client_id WHERE s.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return s, err
}

// SessionByRefresh finds the session whose current refresh token has this hash.
func (d *DB) SessionByRefresh(ctx context.Context, hash string) (Session, error) {
	s, err := scanSession(d.db.QueryRowContext(ctx, `SELECT `+sessionCols+` FROM sessions s LEFT JOIN oauth_clients c ON c.id=s.client_id WHERE s.refresh_hash=?`, hash))
	if errors.Is(err, sql.ErrNoRows) {
		return Session{}, ErrNotFound
	}
	return s, err
}

// RotateRefresh swaps the refresh token hash if it is still oldHash (one use per token), keeps
// oldHash to recognise a replay and extends the session to expires.
func (d *DB) RotateRefresh(ctx context.Context, id, oldHash, newHash string, expires time.Time) error {
	return d.exec1(ctx, `UPDATE sessions SET refresh_hash=?, prev_hash=?, last_used_at=?, expires_at=? WHERE id=? AND refresh_hash=? AND revoked_at IS NULL`,
		newHash, oldHash, unix(time.Now()), unix(expires), id, oldHash)
}

// RevokeReplayed revokes the session whose previous, already spent refresh token has this hash:
// a replay means the token leaked (OAuth 2.1 §4.3.1). It reports whether a session was revoked.
func (d *DB) RevokeReplayed(ctx context.Context, hash string) bool {
	res, err := d.db.ExecContext(ctx, `UPDATE sessions SET revoked_at=? WHERE prev_hash=? AND prev_hash<>'' AND revoked_at IS NULL`, unix(time.Now()), hash)
	if err != nil {
		return false
	}
	n, _ := res.RowsAffected()
	return n > 0
}

// TouchSession records use of an access token, at most once a minute per session.
func (d *DB) TouchSession(ctx context.Context, id string) {
	now := unix(time.Now())
	_, _ = d.db.ExecContext(ctx, `UPDATE sessions SET last_used_at=? WHERE id=? AND last_used_at < ?`, now, id, now-60)
}

// RevokeSession ends a session; its access and refresh tokens stop working.
func (d *DB) RevokeSession(ctx context.Context, id string) error {
	return d.exec1(ctx, `UPDATE sessions SET revoked_at=? WHERE id=? AND revoked_at IS NULL`, unix(time.Now()), id)
}

// Sessions lists sessions, newest first; admin filters by login, active drops revoked and expired.
func (d *DB) Sessions(ctx context.Context, admin string, active bool) ([]Session, error) {
	q := `SELECT ` + sessionCols + ` FROM sessions s LEFT JOIN oauth_clients c ON c.id=s.client_id WHERE (?='' OR s.admin=?)`
	args := []any{admin, admin}
	if active {
		q += ` AND s.revoked_at IS NULL AND s.expires_at > ?`
		args = append(args, unix(time.Now()))
	}
	rows, err := d.db.QueryContext(ctx, q+` ORDER BY s.created_at DESC LIMIT 200`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Session{}
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// --- audit ---

// AuditEntry is one call of a changing tool.
type AuditEntry struct {
	ID     int64     `json:"id"`
	At     time.Time `json:"at"`
	Admin  string    `json:"admin"`
	Client string    `json:"client,omitempty"`
	Tool   string    `json:"tool"`
	Object string    `json:"object,omitempty"`
	Commit string    `json:"commit,omitempty"`
	Error  string    `json:"error,omitempty"`
}

// Audit appends an entry.
func (d *DB) Audit(ctx context.Context, e AuditEntry) error {
	if e.At.IsZero() {
		e.At = time.Now()
	}
	_, err := d.db.ExecContext(ctx, `INSERT INTO audit(at, admin, client, tool, object, commit_hash, error) VALUES(?,?,?,?,?,?,?)`,
		unix(e.At), e.Admin, e.Client, e.Tool, e.Object, e.Commit, e.Error)
	return err
}

// Record appends e with the error of the call it describes; a failure to write it is logged, the
// call's result stands. Callers: the MCP tools and the web admin, under the same tool names.
func (d *DB) Record(ctx context.Context, e AuditEntry, err error) {
	if err != nil {
		e.Error = err.Error()
	}
	if aerr := d.Audit(context.WithoutCancel(ctx), e); aerr != nil {
		log.Printf("audit %s: %v", e.Tool, aerr)
	}
}

// AuditLog returns the latest entries, newest first, optionally for one admin or tool.
func (d *DB) AuditLog(ctx context.Context, admin, tool string, limit int) ([]AuditEntry, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT id, at, admin, client, tool, object, commit_hash, error FROM audit
		WHERE (?='' OR admin=?) AND (?='' OR tool=?) ORDER BY id DESC LIMIT ?`, admin, admin, tool, tool, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []AuditEntry{}
	for rows.Next() {
		var e AuditEntry
		var at int64
		if err := rows.Scan(&e.ID, &at, &e.Admin, &e.Client, &e.Tool, &e.Object, &e.Commit, &e.Error); err != nil {
			return nil, err
		}
		e.At = fromUnix(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// --- errors ---

// ErrorEntry is a recorded server error.
type ErrorEntry struct {
	At      time.Time `json:"at"`
	Source  string    `json:"source"`
	Message string    `json:"message"`
}

// LogError records an error; the table keeps the latest 1000.
func (d *DB) LogError(ctx context.Context, source, msg string) {
	if len(msg) > 2000 {
		msg = strings.ToValidUTF8(msg[:2000], "")
	}
	if _, err := d.db.ExecContext(ctx, `INSERT INTO errors(at, source, message) VALUES(?,?,?)`, unix(time.Now()), source, msg); err == nil {
		_, _ = d.db.ExecContext(ctx, `DELETE FROM errors WHERE id <= (SELECT MAX(id) FROM errors) - 1000`)
	}
}

// Errors returns the latest errors, newest first.
func (d *DB) Errors(ctx context.Context, limit int) ([]ErrorEntry, error) {
	rows, err := d.db.QueryContext(ctx, `SELECT at, source, message FROM errors ORDER BY id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ErrorEntry{}
	for rows.Next() {
		var e ErrorEntry
		var at int64
		if err := rows.Scan(&at, &e.Source, &e.Message); err != nil {
			return nil, err
		}
		e.At = fromUnix(at)
		out = append(out, e)
	}
	return out, rows.Err()
}

// ErrorsSince counts errors recorded after t.
func (d *DB) ErrorsSince(ctx context.Context, t time.Time) (int, error) {
	var n int
	err := d.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM errors WHERE at >= ?`, unix(t)).Scan(&n)
	return n, err
}
