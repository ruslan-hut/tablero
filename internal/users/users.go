// Package users is the accounts of site visitors (stage 8): registration with email and password,
// confirmation and password reset by one-time links, cookie sessions, the special access to
// «Простой учет» with an end date. Admins of the MCP endpoint are a separate table and package
// (state admins, internal/oauth).
package users

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/mail"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	tmail "tablero/internal/mail"
	"tablero/internal/state"
)

// Lifetimes and limits.
const (
	SessionTTL = 30 * 24 * time.Hour
	ConfirmTTL = 48 * time.Hour
	ResetTTL   = time.Hour

	loginFails     = 5                // wrong passwords per email…
	loginFailsSpan = 15 * time.Minute // …lock the email for this long
	loginPerIP     = 20               // sign-in attempts per client per minute
	registerPerIP  = 5                // registrations per client per hour
	mailPerAddress = 3                // letters per address per hour
	mailPerHour    = 200              // letters per hour in all
)

// Errors shown to the visitor. None of them tells whether an email has an account.
var (
	ErrBadCredentials = errors.New("неверный email или пароль")
	ErrUnconfirmed    = errors.New("email не подтверждён: письмо со ссылкой отправлено ещё раз")
	ErrTooMany        = errors.New("слишком много попыток, попробуйте позже")
	ErrBadEmail       = errors.New("неверный email")
	ErrBadLink        = errors.New("ссылка недействительна или устарела")
)

// Config is the service configuration.
type Config struct {
	// PublicURL is the site address for links in letters.
	PublicURL string
	// Now is the clock; nil: time.Now (tests fix it).
	Now func() time.Time
}

// Mailer queues a letter without waiting (mail.Queue).
type Mailer interface {
	Enqueue(m tmail.Message) error
}

// Service is the accounts logic over state.DB and a mail queue.
type Service struct {
	db   *state.DB
	mail Mailer
	cfg  Config
	now  func() time.Time

	failByEmail *window
	loginByIP   *window
	regByIP     *window
	mailByAddr  *window
	mailAll     *window
}

// New makes the service; letters go to q.
func New(db *state.DB, q Mailer, cfg Config) *Service {
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &Service{
		db: db, mail: q, cfg: cfg, now: now,
		failByEmail: newWindow(loginFails, loginFailsSpan),
		loginByIP:   newWindow(loginPerIP, time.Minute),
		regByIP:     newWindow(registerPerIP, time.Hour),
		mailByAddr:  newWindow(mailPerAddress, time.Hour),
		mailAll:     newWindow(mailPerHour, time.Hour),
	}
}

// NormalizeEmail checks a typed email and returns it trimmed, lower-case.
func NormalizeEmail(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	if len(s) > 254 || strings.ContainsAny(s, "\r\n<> ,;\"") {
		return "", ErrBadEmail
	}
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || a.Name != "" {
		return "", ErrBadEmail
	}
	_, domain, _ := strings.Cut(s, "@")
	if !strings.Contains(domain, ".") || strings.HasPrefix(domain, ".") || strings.HasSuffix(domain, ".") {
		return "", ErrBadEmail
	}
	return s, nil
}

func newToken() (token, hash string) {
	b := make([]byte, 32)
	rand.Read(b)
	token = hex.EncodeToString(b)
	return token, HashToken(token)
}

// HashToken is how session and link tokens are stored: the database never holds a usable token.
func HashToken(t string) string {
	s := sha256.Sum256([]byte(t))
	return hex.EncodeToString(s[:])
}

// mailAllowed counts a letter to the address against the per-address and overall limits. It is
// called before a link is created: over the limit the previous link stays valid and nothing is
// sent (the visitor sees the same page either way).
func (s *Service) mailAllowed(to string) bool {
	now := s.now()
	if !s.mailByAddr.allow(to, now) || !s.mailAll.allow("", now) {
		log.Print("users: mail limit, letter dropped")
		return false
	}
	return true
}

// send queues a letter that mailAllowed let through.
func (s *Service) send(to, subject, body string) {
	if err := s.mail.Enqueue(tmail.Message{To: to, Subject: subject, Body: body}); err != nil {
		log.Printf("users: %v, letter %q dropped", err, subject)
	}
}

func (s *Service) link(path, token string) string {
	return strings.TrimRight(s.cfg.PublicURL, "/") + path + "?t=" + token
}

func (s *Service) sendConfirm(ctx context.Context, u state.User) error {
	if !s.mailAllowed(u.Email) {
		return nil
	}
	token, hash := newToken()
	now := s.now()
	if err := s.db.CreateUserToken(ctx, u.ID, state.TokenConfirm, hash, now, now.Add(ConfirmTTL)); err != nil {
		return err
	}
	s.send(u.Email, "Подтверждение email — programmer.com.ua",
		"Здравствуйте!\n\nКто-то (надеемся, вы) зарегистрировался на programmer.com.ua с этим адресом.\n"+
			"Чтобы подтвердить email, откройте ссылку:\n\n"+s.link("/confirm/", token)+"\n\n"+
			"Ссылка действует 48 часов и срабатывает один раз.\n"+
			"Если вы не регистрировались — просто удалите это письмо, учётная запись останется неподтверждённой.\n")
	return nil
}

func (s *Service) sendReset(ctx context.Context, u state.User) error {
	if !s.mailAllowed(u.Email) {
		return nil
	}
	token, hash := newToken()
	now := s.now()
	if err := s.db.CreateUserToken(ctx, u.ID, state.TokenReset, hash, now, now.Add(ResetTTL)); err != nil {
		return err
	}
	s.send(u.Email, "Сброс пароля — programmer.com.ua",
		"Здравствуйте!\n\nДля вашей учётной записи на programmer.com.ua запрошен сброс пароля.\n"+
			"Чтобы задать новый пароль, откройте ссылку:\n\n"+s.link("/reset/", token)+"\n\n"+
			"Ссылка действует 1 час и срабатывает один раз.\n"+
			"Если вы не запрашивали сброс — удалите письмо, пароль останется прежним.\n")
	return nil
}

// Register creates an unconfirmed account and sends the confirmation link. For an email that
// already has an account it sends a reminder instead, so the result never tells the two apart.
// client is the visitor's address for the rate limit.
func (s *Service) Register(ctx context.Context, email, pw, client string) error {
	email, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	if err := checkLength(pw); err != nil {
		return err
	}
	if !s.regByIP.allow(client, s.now()) {
		return ErrTooMany
	}
	hash, err := HashPassword(pw)
	if err != nil {
		return err
	}
	u, err := s.db.CreateUser(ctx, state.User{Email: email, PasswordHash: hash, Source: state.SourceSite})
	if errors.Is(err, state.ErrEmailTaken) {
		old, err := s.db.UserByEmail(ctx, email)
		if err != nil {
			return err
		}
		switch {
		case old.Disabled:
		case !old.Confirmed():
			// The new registration wins: whoever registered someone else's email before cannot
			// keep a password they know once the owner confirms it.
			if err := s.db.SetUserPassword(ctx, old.ID, hash, ""); err != nil {
				return err
			}
			return s.sendConfirm(ctx, old)
		default:
			if !s.mailAllowed(email) {
				return nil
			}
			s.send(email, "Вы уже зарегистрированы — programmer.com.ua",
				"Здравствуйте!\n\nКто-то пытался зарегистрироваться на programmer.com.ua с этим адресом, но учётная запись уже есть.\n"+
					"Войти: "+strings.TrimRight(s.cfg.PublicURL, "/")+"/login/\n"+
					"Забыли пароль: "+strings.TrimRight(s.cfg.PublicURL, "/")+"/reset/\n\n"+
					"Если это были не вы — ничего делать не нужно.\n")
		}
		return nil
	}
	if err != nil {
		return err
	}
	return s.sendConfirm(ctx, u)
}

// Confirm spends a confirmation link and marks the email confirmed. A disabled account's link
// does nothing.
func (s *Service) Confirm(ctx context.Context, token string) (state.User, error) {
	id, err := s.db.PeekUserToken(ctx, state.TokenConfirm, HashToken(token), s.now())
	if errors.Is(err, state.ErrNotFound) {
		return state.User{}, ErrBadLink
	}
	if err != nil {
		return state.User{}, err
	}
	if u, err := s.db.UserByID(ctx, id); err != nil || u.Disabled {
		return state.User{}, ErrBadLink
	}
	if _, err := s.db.UseUserToken(ctx, state.TokenConfirm, HashToken(token), s.now()); err != nil {
		return state.User{}, ErrBadLink
	}
	if err := s.db.ConfirmUser(ctx, id, s.now()); err != nil {
		return state.User{}, err
	}
	return s.db.UserByID(ctx, id)
}

// checkLength refuses a password no hash should ever see: bcrypt reads 72 bytes, and an endless
// one would cost the legacy hashes CPU time.
func checkLength(pw string) error {
	if len(pw) > MaxPassword {
		return ErrWeakPassword
	}
	return nil
}

// verify checks the password with constant cost: unknown accounts and the fast legacy hashes also
// pay one bcrypt, so the time does not tell them apart from bcrypt accounts.
func verify(hash, pw string) (ok, legacy bool) {
	if !strings.HasPrefix(hash, "$2") {
		bcrypt.CompareHashAndPassword(dummyHash, []byte(pw))
	}
	return CheckPassword(hash, pw)
}

// Login checks email and password. A legacy WordPress hash is replaced by bcrypt on success.
func (s *Service) Login(ctx context.Context, email, pw, client string) (state.User, error) {
	now := s.now()
	if !s.loginByIP.allow(client, now) {
		return state.User{}, ErrTooMany
	}
	email, err := NormalizeEmail(email)
	if err != nil || checkLength(pw) != nil {
		return state.User{}, ErrBadCredentials
	}
	if s.failByEmail.blocked(email, now) {
		return state.User{}, ErrTooMany
	}
	u, err := s.db.UserByEmail(ctx, email)
	if errors.Is(err, state.ErrNotFound) {
		verify("", pw)
		s.failByEmail.allow(email, now)
		return state.User{}, ErrBadCredentials
	}
	if err != nil {
		return state.User{}, err
	}
	ok, legacy := verify(u.PasswordHash, pw)
	if !ok {
		s.failByEmail.allow(email, now)
		return state.User{}, ErrBadCredentials
	}
	if u.Disabled {
		return state.User{}, ErrBadCredentials
	}
	s.failByEmail.reset(email)
	if legacy {
		if h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost); err == nil {
			if err := s.db.RehashUserPassword(ctx, u.ID, u.PasswordHash, string(h)); err != nil {
				return state.User{}, err
			}
		}
	}
	if !u.Confirmed() {
		if err := s.sendConfirm(ctx, u); err != nil {
			return state.User{}, err
		}
		return state.User{}, ErrUnconfirmed
	}
	s.db.TouchLogin(ctx, u.ID, now)
	return u, nil
}

// NewSession signs the user in: the returned token goes to the cookie.
func (s *Service) NewSession(ctx context.Context, userID int64) (string, error) {
	token, hash := newToken()
	now := s.now()
	err := s.db.CreateUserSession(ctx, state.UserSession{Hash: hash, UserID: userID, CreatedAt: now, LastUsed: now, ExpiresAt: now.Add(SessionTTL)})
	return token, err
}

// Session returns the signed-in user of a cookie token; ok is false for an unknown, expired or
// disabled one.
func (s *Service) Session(ctx context.Context, token string) (state.User, string, bool) {
	if token == "" || len(token) > 128 {
		return state.User{}, "", false
	}
	now := s.now()
	sess, u, err := s.db.UserSessionByHash(ctx, HashToken(token), now)
	if err != nil || u.Disabled {
		return state.User{}, "", false
	}
	if now.Sub(sess.LastUsed) > time.Hour {
		s.db.TouchUserSession(ctx, sess.Hash, now)
	}
	return u, sess.Hash, true
}

// Logout ends the session of a cookie token.
func (s *Service) Logout(ctx context.Context, token string) error {
	return s.db.DeleteUserSession(ctx, HashToken(token))
}

// RequestReset sends a reset link if the email has an active account; the result is the same
// either way.
func (s *Service) RequestReset(ctx context.Context, email, client string) error {
	email, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	if !s.regByIP.allow("reset:"+client, s.now()) {
		return ErrTooMany
	}
	u, err := s.db.UserByEmail(ctx, email)
	if errors.Is(err, state.ErrNotFound) || (err == nil && u.Disabled) {
		return nil
	}
	if err != nil {
		return err
	}
	return s.sendReset(ctx, u)
}

// CheckReset reports whether a reset link is still valid, without spending it.
func (s *Service) CheckReset(ctx context.Context, token string) bool {
	_, err := s.db.PeekUserToken(ctx, state.TokenReset, HashToken(token), s.now())
	return err == nil
}

// Reset spends a reset link and sets a new password; all sessions of the user end. The email
// counts as confirmed: the link came to it. The link is checked before any hashing, and attempts
// are limited per client.
func (s *Service) Reset(ctx context.Context, token, pw, client string) (state.User, error) {
	if err := checkLength(pw); err != nil {
		return state.User{}, err
	}
	if !s.loginByIP.allow("reset:"+client, s.now()) {
		return state.User{}, ErrTooMany
	}
	id, err := s.db.PeekUserToken(ctx, state.TokenReset, HashToken(token), s.now())
	if err != nil {
		return state.User{}, ErrBadLink
	}
	if u, err := s.db.UserByID(ctx, id); err != nil || u.Disabled {
		return state.User{}, ErrBadLink
	}
	hash, err := HashPassword(pw)
	if err != nil {
		return state.User{}, err
	}
	if _, err := s.db.UseUserToken(ctx, state.TokenReset, HashToken(token), s.now()); err != nil {
		return state.User{}, ErrBadLink
	}
	if err := s.db.SetUserPassword(ctx, id, hash, ""); err != nil {
		return state.User{}, err
	}
	if err := s.db.ConfirmUser(ctx, id, s.now()); err != nil {
		return state.User{}, err
	}
	return s.db.UserByID(ctx, id)
}

// Errors of the account page.
var (
	ErrWrongPassword = errors.New("пароль неверный")
)

// checkCurrent verifies the password of a signed-in user, counted against the same lock as
// sign-in: a stolen session cannot be used to guess the password.
func (s *Service) checkCurrent(u state.User, pw string) error {
	now := s.now()
	if s.failByEmail.blocked(u.Email, now) {
		return ErrTooMany
	}
	if checkLength(pw) != nil {
		s.failByEmail.allow(u.Email, now)
		return ErrWrongPassword
	}
	if ok, _ := verify(u.PasswordHash, pw); !ok {
		s.failByEmail.allow(u.Email, now)
		return ErrWrongPassword
	}
	return nil
}

// ChangePassword sets a new password after checking the old one; other sessions and pending reset
// links end, keep (the current session hash) stays.
func (s *Service) ChangePassword(ctx context.Context, u state.User, keep, old, pw string) error {
	if err := checkLength(pw); err != nil {
		return err
	}
	if err := s.checkCurrent(u, old); err != nil {
		return err
	}
	hash, err := HashPassword(pw)
	if err != nil {
		return err
	}
	return s.db.SetUserPassword(ctx, u.ID, hash, keep)
}

// DeleteAccount removes the account after checking its password.
func (s *Service) DeleteAccount(ctx context.Context, u state.User, pw string) error {
	if err := s.checkCurrent(u, pw); err != nil {
		return err
	}
	return s.db.DeleteUser(ctx, u.ID)
}

// LogDownload records a download of a protected file by the user.
func (s *Service) LogDownload(ctx context.Context, userID int64, file string) error {
	return s.db.LogDownload(ctx, userID, file, s.now())
}

// ResendConfirmation sends a new confirmation link to an unconfirmed user (admin tool).
func (s *Service) ResendConfirmation(ctx context.Context, id int64) error {
	u, err := s.db.UserByID(ctx, id)
	if err != nil {
		return err
	}
	if u.Confirmed() {
		return fmt.Errorf("email %s уже подтверждён", u.Email)
	}
	if u.Disabled {
		return fmt.Errorf("учётная запись %s отключена", u.Email)
	}
	return s.sendConfirm(ctx, u)
}
