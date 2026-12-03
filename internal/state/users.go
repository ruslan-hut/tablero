package state

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Site visitors with accounts (stage 8), apart from the admins of the MCP endpoint: email and
// password, one-time links for confirmation and reset, cookie sessions, the special access to
// «Простой учет» with an end date, and the log of protected downloads.
const usersSchema = `
CREATE TABLE IF NOT EXISTS users (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	email TEXT NOT NULL UNIQUE COLLATE NOCASE,
	login TEXT NOT NULL DEFAULT '',
	password_hash TEXT NOT NULL,
	source TEXT NOT NULL DEFAULT 'site',
	confirmed_at INTEGER,
	disabled INTEGER NOT NULL DEFAULT 0,
	access_until INTEGER,
	created_at INTEGER NOT NULL,
	updated_at INTEGER NOT NULL,
	last_login_at INTEGER
);
CREATE TABLE IF NOT EXISTS user_sessions (
	hash TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	created_at INTEGER NOT NULL,
	last_used_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS user_sessions_user ON user_sessions(user_id);
CREATE TABLE IF NOT EXISTS user_tokens (
	hash TEXT PRIMARY KEY,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	kind TEXT NOT NULL,
	created_at INTEGER NOT NULL,
	expires_at INTEGER NOT NULL,
	used_at INTEGER
);
CREATE INDEX IF NOT EXISTS user_tokens_user ON user_tokens(user_id, kind);
CREATE TABLE IF NOT EXISTS downloads (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	at INTEGER NOT NULL,
	user_id INTEGER NOT NULL REFERENCES users(id) ON DELETE CASCADE,
	file TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS downloads_at ON downloads(at);
CREATE TABLE IF NOT EXISTS kv (
	key TEXT PRIMARY KEY,
	value BLOB NOT NULL
);
`

// User sources.
const (
	SourceSite = "site"
	SourceWP   = "wp"
)

// Token kinds.
const (
	TokenConfirm = "confirm"
	TokenReset   = "reset"
)

// ErrEmailTaken is CreateUser with an email that already has an account.
var ErrEmailTaken = errors.New("email taken")

// User is a site visitor with an account.
type User struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
	// Login is the WordPress login of an imported user; empty for new ones.
	Login        string `json:"login,omitempty"`
	PasswordHash string `json:"-"`
	// Source is "site" or "wp".
	Source      string    `json:"source"`
	ConfirmedAt time.Time `json:"confirmed_at,omitzero"`
	Disabled    bool      `json:"disabled"`
	// AccessUntil is the end of the special access to «Простой учет»; zero: never had it.
	AccessUntil time.Time `json:"access_until,omitzero"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
	LastLoginAt time.Time `json:"last_login_at,omitzero"`
}

// Confirmed reports whether the email was confirmed.
func (u User) Confirmed() bool { return !u.ConfirmedAt.IsZero() }

// HasAccess reports whether the special access is active at t.
func (u User) HasAccess(t time.Time) bool { return !u.Disabled && t.Before(u.AccessUntil) }

// AccessState is the special access at t: "active", "expired" (had it, ended) or "none".
func (u User) AccessState(t time.Time) string {
	switch {
	case u.HasAccess(t):
		return "active"
	case !u.AccessUntil.IsZero():
		return "expired"
	}
	return "none"
}

// Name is what the site shows for the user: the WordPress login, else the part of the email
// before @.
func (u User) Name() string {
	if u.Login != "" {
		return u.Login
	}
	name, _, _ := strings.Cut(u.Email, "@")
	return name
}

const userCols = `id, email, login, password_hash, source, confirmed_at, disabled, access_until, created_at, updated_at, last_login_at`

func scanUser(sc interface{ Scan(...any) error }) (User, error) {
	var u User
	var conf, acc, last sql.NullInt64
	var dis int
	var c, up int64
	if err := sc.Scan(&u.ID, &u.Email, &u.Login, &u.PasswordHash, &u.Source, &conf, &dis, &acc, &c, &up, &last); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return User{}, ErrNotFound
		}
		return User{}, err
	}
	u.ConfirmedAt, u.AccessUntil, u.LastLoginAt = fromUnix(conf.Int64), fromUnix(acc.Int64), fromUnix(last.Int64)
	u.Disabled, u.CreatedAt, u.UpdatedAt = dis != 0, fromUnix(c), fromUnix(up)
	return u, nil
}

func nullUnix(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return unix(t)
}

// CreateUser adds a user and returns it with its id; ErrEmailTaken if the email has an account.
func (d *DB) CreateUser(ctx context.Context, u User) (User, error) {
	now := time.Now().UTC().Truncate(time.Second)
	if u.CreatedAt.IsZero() {
		u.CreatedAt = now
	}
	u.UpdatedAt = now
	if u.Source == "" {
		u.Source = SourceSite
	}
	res, err := d.db.ExecContext(ctx, `INSERT INTO users(email, login, password_hash, source, confirmed_at, disabled, access_until, created_at, updated_at)
		VALUES(?,?,?,?,?,?,?,?,?)`, u.Email, u.Login, u.PasswordHash, u.Source, nullUnix(u.ConfirmedAt), boolInt(u.Disabled),
		nullUnix(u.AccessUntil), unix(u.CreatedAt), unix(u.UpdatedAt))
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return User{}, ErrEmailTaken
		}
		return User{}, err
	}
	u.ID, err = res.LastInsertId()
	return u, err
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// UserByID returns one user.
func (d *DB) UserByID(ctx context.Context, id int64) (User, error) {
	return scanUser(d.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE id=?`, id))
}

// UserByEmail returns the user with this email, case-insensitive.
func (d *DB) UserByEmail(ctx context.Context, email string) (User, error) {
	return scanUser(d.db.QueryRowContext(ctx, `SELECT `+userCols+` FROM users WHERE email=?`, email))
}

// UserFilter selects users for Users.
type UserFilter struct {
	// Query matches a part of the email or login.
	Query string
	// Access is "active" (special access now), "expired" (had it, ended), "none" or empty for all.
	Access string
	// Status is "disabled", "unconfirmed" or empty for all.
	Status string
	Limit  int
}

// Users lists users by id, newest first.
func (d *DB) Users(ctx context.Context, f UserFilter, now time.Time) ([]User, error) {
	q := `SELECT ` + userCols + ` FROM users WHERE 1=1`
	var args []any
	if f.Query != "" {
		q += ` AND (email LIKE ? ESCAPE '\' OR login LIKE ? ESCAPE '\')`
		like := "%" + strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(f.Query) + "%"
		args = append(args, like, like)
	}
	switch f.Access {
	case "":
	case "active":
		q += ` AND access_until > ? AND disabled=0`
		args = append(args, unix(now))
	case "expired":
		q += ` AND access_until IS NOT NULL AND access_until <= ?`
		args = append(args, unix(now))
	case "none":
		q += ` AND access_until IS NULL`
	default:
		return nil, fmt.Errorf("access %q: active, expired or none", f.Access)
	}
	switch f.Status {
	case "":
	case "disabled":
		q += ` AND disabled=1`
	case "unconfirmed":
		q += ` AND confirmed_at IS NULL`
	default:
		return nil, fmt.Errorf("status %q: disabled or unconfirmed", f.Status)
	}
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	q += ` ORDER BY id DESC LIMIT ?`
	args = append(args, f.Limit)
	rows, err := d.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// SetUserPassword replaces the password hash, ends every session of the user except keep (the
// hash of the session that changed it; empty ends all) and every pending reset link.
func (d *DB) SetUserPassword(ctx context.Context, id int64, hash string, keep string) error {
	if err := d.exec1(ctx, `UPDATE users SET password_hash=?, updated_at=? WHERE id=?`, hash, unix(time.Now()), id); err != nil {
		return err
	}
	if _, err := d.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id=? AND hash<>?`, id, keep); err != nil {
		return err
	}
	// A reset link sent before the change must not undo it.
	_, err := d.db.ExecContext(ctx, `UPDATE user_tokens SET used_at=? WHERE user_id=? AND kind=? AND used_at IS NULL`,
		unix(time.Now()), id, TokenReset)
	return err
}

// RehashUserPassword replaces the legacy hash old after a successful sign-in, sessions untouched.
// If the password changed meanwhile (reset, change), the newer hash stays and nothing happens.
func (d *DB) RehashUserPassword(ctx context.Context, id int64, old, hash string) error {
	_, err := d.db.ExecContext(ctx, `UPDATE users SET password_hash=?, updated_at=? WHERE id=? AND password_hash=?`,
		hash, unix(time.Now()), id, old)
	return err
}

// ConfirmUser marks the email confirmed at t (once: a later call keeps the first time).
func (d *DB) ConfirmUser(ctx context.Context, id int64, t time.Time) error {
	return d.exec1(ctx, `UPDATE users SET confirmed_at=COALESCE(confirmed_at, ?), updated_at=? WHERE id=?`, unix(t), unix(time.Now()), id)
}

// SetUserDisabled disables or re-enables a user; disabling ends the user's sessions.
func (d *DB) SetUserDisabled(ctx context.Context, id int64, disabled bool) error {
	if err := d.exec1(ctx, `UPDATE users SET disabled=?, updated_at=? WHERE id=?`, boolInt(disabled), unix(time.Now()), id); err != nil {
		return err
	}
	if disabled {
		_, err := d.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id=?`, id)
		return err
	}
	return nil
}

// SetAccessUntil sets the end of the special access; zero removes it (as if never granted).
func (d *DB) SetAccessUntil(ctx context.Context, id int64, until time.Time) error {
	return d.exec1(ctx, `UPDATE users SET access_until=?, updated_at=? WHERE id=?`, nullUnix(until), unix(time.Now()), id)
}

// TouchLogin records a successful sign-in.
func (d *DB) TouchLogin(ctx context.Context, id int64, t time.Time) {
	d.db.ExecContext(ctx, `UPDATE users SET last_login_at=? WHERE id=?`, unix(t), id)
}

// DeleteUser removes the user with sessions, tokens and download records.
func (d *DB) DeleteUser(ctx context.Context, id int64) error {
	return d.exec1(ctx, `DELETE FROM users WHERE id=?`, id)
}

// --- sessions ---

// UserSession is a signed-in browser; the cookie carries the token, the table its hash.
type UserSession struct {
	Hash      string
	UserID    int64
	CreatedAt time.Time
	LastUsed  time.Time
	ExpiresAt time.Time
}

// CreateUserSession stores a session.
func (d *DB) CreateUserSession(ctx context.Context, s UserSession) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO user_sessions(hash, user_id, created_at, last_used_at, expires_at) VALUES(?,?,?,?,?)`,
		s.Hash, s.UserID, unix(s.CreatedAt), unix(s.LastUsed), unix(s.ExpiresAt))
	return err
}

// UserSessionByHash returns a session that has not expired at now, with its user.
func (d *DB) UserSessionByHash(ctx context.Context, hash string, now time.Time) (UserSession, User, error) {
	var s UserSession
	var c, l, e int64
	err := d.db.QueryRowContext(ctx, `SELECT hash, user_id, created_at, last_used_at, expires_at FROM user_sessions WHERE hash=? AND expires_at > ?`,
		hash, unix(now)).Scan(&s.Hash, &s.UserID, &c, &l, &e)
	if errors.Is(err, sql.ErrNoRows) {
		return UserSession{}, User{}, ErrNotFound
	}
	if err != nil {
		return UserSession{}, User{}, err
	}
	s.CreatedAt, s.LastUsed, s.ExpiresAt = fromUnix(c), fromUnix(l), fromUnix(e)
	u, err := d.UserByID(ctx, s.UserID)
	return s, u, err
}

// TouchUserSession records use of a session.
func (d *DB) TouchUserSession(ctx context.Context, hash string, t time.Time) {
	d.db.ExecContext(ctx, `UPDATE user_sessions SET last_used_at=? WHERE hash=?`, unix(t), hash)
}

// DeleteUserSession ends one session (sign-out).
func (d *DB) DeleteUserSession(ctx context.Context, hash string) error {
	_, err := d.db.ExecContext(ctx, `DELETE FROM user_sessions WHERE hash=?`, hash)
	return err
}

// --- one-time tokens ---

// CreateUserToken stores a one-time link token (its hash) of kind for the user. Earlier unused
// tokens of the same kind stop working: only the latest link is valid.
func (d *DB) CreateUserToken(ctx context.Context, userID int64, kind, hash string, now, expires time.Time) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE user_tokens SET used_at=? WHERE user_id=? AND kind=? AND used_at IS NULL`, unix(now), userID, kind); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_tokens(hash, user_id, kind, created_at, expires_at) VALUES(?,?,?,?,?)`,
		hash, userID, kind, unix(now), unix(expires)); err != nil {
		return err
	}
	return tx.Commit()
}

// UseUserToken spends a token of kind: it must exist, be unused and unexpired at now. Returns the
// user id; ErrNotFound otherwise.
func (d *DB) UseUserToken(ctx context.Context, kind, hash string, now time.Time) (int64, error) {
	var id int64
	err := d.db.QueryRowContext(ctx, `UPDATE user_tokens SET used_at=? WHERE hash=? AND kind=? AND used_at IS NULL AND expires_at > ? RETURNING user_id`,
		unix(now), hash, kind, unix(now)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

// PeekUserToken is UseUserToken without spending it: the reset form checks the link before the
// visitor types a new password.
func (d *DB) PeekUserToken(ctx context.Context, kind, hash string, now time.Time) (int64, error) {
	var id int64
	err := d.db.QueryRowContext(ctx, `SELECT user_id FROM user_tokens WHERE hash=? AND kind=? AND used_at IS NULL AND expires_at > ?`,
		hash, kind, unix(now)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrNotFound
	}
	return id, err
}

// --- downloads ---

// Download is one download of a protected file.
type Download struct {
	At     time.Time `json:"at"`
	UserID int64     `json:"user_id"`
	Email  string    `json:"email"`
	File   string    `json:"file"`
}

// LogDownload records that the user downloaded file.
func (d *DB) LogDownload(ctx context.Context, userID int64, file string, t time.Time) error {
	_, err := d.db.ExecContext(ctx, `INSERT INTO downloads(at, user_id, file) VALUES(?,?,?)`, unix(t), userID, file)
	return err
}

// RenameDownloads moves the log of file old to file to (a renamed archive file).
func (d *DB) RenameDownloads(ctx context.Context, old, to string) error {
	_, err := d.db.ExecContext(ctx, `UPDATE downloads SET file=? WHERE file=?`, to, old)
	return err
}

// Downloads lists recent downloads, newest first; userID or file narrow it when set.
func (d *DB) Downloads(ctx context.Context, userID int64, file string, limit int) ([]Download, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	q := `SELECT d.at, d.user_id, u.email, d.file FROM downloads d JOIN users u ON u.id=d.user_id WHERE 1=1`
	var args []any
	if userID != 0 {
		q += ` AND d.user_id=?`
		args = append(args, userID)
	}
	if file != "" {
		q += ` AND d.file=?`
		args = append(args, file)
	}
	q += ` ORDER BY d.id DESC LIMIT ?`
	args = append(args, limit)
	rows, err := d.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Download{}
	for rows.Next() {
		var dl Download
		var at int64
		if err := rows.Scan(&at, &dl.UserID, &dl.Email, &dl.File); err != nil {
			return nil, err
		}
		dl.At = fromUnix(at)
		out = append(out, dl)
	}
	return out, rows.Err()
}

// --- keys ---

// Key returns the random secret named name, creating n bytes of it on first use. It lives in the
// database, so it survives restarts without a config entry.
func (d *DB) Key(ctx context.Context, name string, n int) ([]byte, error) {
	var v []byte
	err := d.db.QueryRowContext(ctx, `SELECT value FROM kv WHERE key=?`, name).Scan(&v)
	if err == nil {
		return v, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	v = make([]byte, n)
	rand.Read(v)
	if _, err := d.db.ExecContext(ctx, `INSERT OR IGNORE INTO kv(key, value) VALUES(?,?)`, name, v); err != nil {
		return nil, err
	}
	err = d.db.QueryRowContext(ctx, `SELECT value FROM kv WHERE key=?`, name).Scan(&v)
	return v, err
}
