package users

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"tablero/internal/state"
)

// Form field names the pages must use.
const (
	FieldCSRF     = "csrf"
	FieldTime     = "ts"
	FieldHoneypot = "website"
)

// Web is the HTTP side of the service: session cookie, current user in the request context and the
// protection of forms (CSRF token, honeypot, minimal fill time).
type Web struct {
	svc *Service
	key []byte
	// secure: the site is served over HTTPS; cookies get Secure and the __Host- prefix.
	secure     bool
	origin     string
	trustProxy bool
}

// WebConfig configures NewWeb.
type WebConfig struct {
	// PublicURL is the site address; https makes cookies Secure, its origin is the only one
	// accepted on forms.
	PublicURL string
	// Key signs the fill-time field (state.DB.Key).
	Key []byte
	// TrustProxy takes the client address from X-Forwarded-For (last hop) for rate limits, on
	// connections from the loopback only: behind a local reverse proxy that sets it.
	TrustProxy bool
}

// NewWeb makes the HTTP side of svc.
func NewWeb(svc *Service, c WebConfig) *Web {
	w := &Web{svc: svc, key: c.Key, trustProxy: c.TrustProxy}
	if u, err := url.Parse(c.PublicURL); err == nil {
		w.secure = u.Scheme == "https"
		w.origin = u.Scheme + "://" + u.Host
	}
	return w
}

// Service returns the accounts logic.
func (w *Web) Service() *Service { return w.svc }

func (w *Web) cookieName(base string) string {
	if w.secure {
		return "__Host-" + base
	}
	return base
}

func (w *Web) setCookie(rw http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(rw, &http.Cookie{Name: w.cookieName(name), Value: value, Path: "/", MaxAge: maxAge,
		HttpOnly: true, Secure: w.secure, SameSite: http.SameSiteLaxMode})
}

// Current is the signed-in visitor of a request.
type Current struct {
	User state.User
	// session is the hash of the session, kept on a password change.
	session string
	token   string
}

type ctxKey struct{}

// FromContext returns the signed-in visitor, if any.
func FromContext(ctx context.Context) (Current, bool) {
	c, ok := ctx.Value(ctxKey{}).(Current)
	return c, ok
}

// Middleware puts the signed-in visitor of the session cookie into the request context.
func (w *Web) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie(w.cookieName("sid")); err == nil {
			if u, hash, ok := w.svc.Session(r.Context(), c.Value); ok {
				r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, Current{User: u, session: hash, token: c.Value}))
			}
		}
		next.ServeHTTP(rw, r)
	})
}

// SignIn starts a session for the user and sets the cookie.
func (w *Web) SignIn(rw http.ResponseWriter, r *http.Request, u state.User) error {
	token, err := w.svc.NewSession(r.Context(), u.ID)
	if err != nil {
		return err
	}
	w.setCookie(rw, "sid", token, int(SessionTTL.Seconds()))
	return nil
}

// SignOut ends the current session and clears the cookie.
func (w *Web) SignOut(rw http.ResponseWriter, r *http.Request) {
	if c, ok := FromContext(r.Context()); ok {
		w.svc.Logout(r.Context(), c.token)
	}
	w.setCookie(rw, "sid", "", -1)
}

// ChangePassword changes the password of the current visitor, keeping this session.
func (w *Web) ChangePassword(r *http.Request, old, pw string) error {
	c, ok := FromContext(r.Context())
	if !ok {
		return errors.New("нужен вход")
	}
	return w.svc.ChangePassword(r.Context(), c.User, c.session, old, pw)
}

// Client is the visitor's address for rate limits.
// With TrustProxy the X-Forwarded-For header counts only on connections from the loopback (the
// local nginx): a client that reaches the port directly cannot pick its own address.
func (w *Web) Client(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if w.trustProxy {
		if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
			if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
				parts := strings.Split(xff, ",")
				return clientKey(strings.TrimSpace(parts[len(parts)-1]))
			}
		}
	}
	return clientKey(host)
}

// clientKey groups IPv6 clients by /64: one host usually owns the whole network.
func clientKey(addr string) string {
	ip := net.ParseIP(addr)
	if ip == nil || ip.To4() != nil {
		return addr
	}
	return ip.Mask(net.CIDRMask(64, 128)).String() + "/64"
}

// FormGuard is the hidden part of a protected form.
type FormGuard struct {
	CSRF string
	Time string
}

// Guard returns the hidden fields of a form and sets the CSRF cookie if the visitor has none.
func (w *Web) Guard(rw http.ResponseWriter, r *http.Request) FormGuard {
	tok := ""
	if c, err := r.Cookie(w.cookieName("csrf")); err == nil && len(c.Value) == 64 {
		tok = c.Value
	} else {
		tok, _ = newToken()
		w.setCookie(rw, "csrf", tok, 0)
	}
	ts := strconv.FormatInt(w.svc.now().Unix(), 10)
	return FormGuard{CSRF: tok, Time: ts + "." + w.sign(ts)}
}

func (w *Web) sign(s string) string {
	m := hmac.New(sha256.New, w.key)
	m.Write([]byte(s))
	return hex.EncodeToString(m.Sum(nil))[:32]
}

// Form errors.
var (
	ErrForm = errors.New("форма устарела, обновите страницу и отправьте ещё раз")
	ErrSpam = errors.New("форма отправлена слишком быстро, попробуйте ещё раз")
)

// formMaxAge is how long a page with a form may stay open.
const formMaxAge = 6 * time.Hour

// Check validates a POSTed form: same origin, CSRF cookie equal to the field, empty honeypot and,
// with minFill > 0, at least minFill between showing and sending the form (bots post at once).
func (w *Web) Check(r *http.Request, minFill time.Duration) error {
	if o := r.Header.Get("Origin"); o != "" && o != "null" && w.origin != "" && o != w.origin {
		return ErrForm
	}
	c, err := r.Cookie(w.cookieName("csrf"))
	if err != nil || subtle.ConstantTimeCompare([]byte(c.Value), []byte(r.PostFormValue(FieldCSRF))) != 1 {
		return ErrForm
	}
	if r.PostFormValue(FieldHoneypot) != "" {
		return ErrSpam
	}
	ts, mac, ok := strings.Cut(r.PostFormValue(FieldTime), ".")
	if !ok || !hmac.Equal([]byte(mac), []byte(w.sign(ts))) {
		return ErrForm
	}
	sec, err := strconv.ParseInt(ts, 10, 64)
	if err != nil {
		return ErrForm
	}
	age := w.svc.now().Sub(time.Unix(sec, 0))
	if age > formMaxAge {
		return ErrForm
	}
	if age < minFill {
		return ErrSpam
	}
	return nil
}
