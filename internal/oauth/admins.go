package oauth

import (
	"context"
	"errors"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"tablero/internal/state"
)

// Sign-in errors of the admins.
var (
	ErrTooMany        = errors.New("слишком много попыток, попробуйте позже")
	ErrBadCredentials = errors.New("неверный логин или пароль")
)

// WebClient is the client_id of the web admin's sessions: they live in the sessions table next to
// the OAuth ones, so list_sessions shows them, revoke_session and disable_admin end them.
const WebClient = "web"

// WebSessionTTL is how long a web admin sign-in lasts.
const WebSessionTTL = 12 * time.Hour

// webPrefix keeps the web cookie and refresh tokens apart: the hash of one never finds a session
// by the other.
const webPrefix = "web:"

// Admins checks admin passwords for every sign-in form (/oauth/authorize, the web admin) under one
// set of limits: 20 attempts a minute in all, a login locked for 15 minutes after 5 wrong passwords.
type Admins struct {
	db      *state.DB
	lockout *lockout
	limiter *limiter
	now     func() time.Time
}

// NewAdmins makes the checker over the admins table.
func NewAdmins(db *state.DB) *Admins {
	return &Admins{db: db, lockout: newLockout(), limiter: newLimiter(20, time.Minute), now: time.Now}
}

// Check returns the enabled admin of login and password. Unknown logins cost the same bcrypt.
func (a *Admins) Check(ctx context.Context, login, pw string) (state.Admin, error) {
	login = strings.ToLower(strings.TrimSpace(login))
	now := a.now()
	if login == "" || pw == "" {
		return state.Admin{}, ErrBadCredentials
	}
	if !a.limiter.allow(now) || a.lockout.locked(login, now) {
		return state.Admin{}, ErrTooMany
	}
	ad, err := a.db.Admin(ctx, login)
	if err != nil {
		ad.PasswordHash = dummyHash
	}
	if bcrypt.CompareHashAndPassword([]byte(ad.PasswordHash), []byte(pw)) != nil || err != nil || ad.Disabled {
		a.lockout.fail(login, now)
		return state.Admin{}, ErrBadCredentials
	}
	a.lockout.reset(login)
	return ad, nil
}

// StartWeb opens a web admin session; the token goes to the cookie, the table keeps its hash.
func (a *Admins) StartWeb(ctx context.Context, login string) (string, error) {
	token, id := randomToken(32), randomToken(12)
	if token == "" || id == "" {
		return "", errors.New("no randomness")
	}
	now := a.now().UTC()
	err := a.db.CreateSession(ctx, state.Session{ID: id, Admin: login, ClientID: WebClient, CreatedAt: now, ExpiresAt: now.Add(WebSessionTTL)},
		hashToken(webPrefix+token))
	return token, err
}

// Web returns the admin and the session of a web cookie token: active session, enabled admin.
func (a *Admins) Web(ctx context.Context, token string) (state.Admin, state.Session, error) {
	if token == "" || len(token) > 128 {
		return state.Admin{}, state.Session{}, state.ErrNotFound
	}
	sess, err := a.db.SessionByRefresh(ctx, hashToken(webPrefix+token))
	if err != nil {
		return state.Admin{}, state.Session{}, err
	}
	if sess.ClientID != WebClient || !sess.Active(a.now()) {
		return state.Admin{}, state.Session{}, state.ErrNotFound
	}
	ad, err := a.db.Admin(ctx, sess.Admin)
	if err != nil || ad.Disabled {
		return state.Admin{}, state.Session{}, state.ErrNotFound
	}
	a.db.TouchSession(ctx, sess.ID)
	return ad, sess, nil
}
