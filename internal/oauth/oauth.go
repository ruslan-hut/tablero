// Package oauth makes tablero an OAuth 2.1 authorization server for one audience: MCP clients of the
// admins (Claude Code, claude.ai).
//
// It implements what those clients need: RFC 9728 protected-resource metadata, RFC 8414
// authorization-server metadata, RFC 7591 dynamic client registration, the authorization-code grant
// with mandatory PKCE (S256), refresh tokens with rotation and RFC 7009 revocation. /oauth/authorize
// checks an admin's login and password; there is no registration of users.
//
// A sign-in is a session in SQLite. The access token is a short HS256 JWT naming the session; the
// refresh token is opaque, stored hashed and replaced on every use. Revoking the session (MCP tool
// revoke_session, /oauth/revoke, disabling the admin) stops both at once.
package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"tablero/internal/state"
)

// Paths of the authorization server and the protected resource.
const (
	BasePath             = "/oauth"
	MCPPath              = "/mcp"
	ResourceMetadataPath = "/.well-known/oauth-protected-resource"
	audience             = "tablero-mcp"
)

// Config of the authorization server.
type Config struct {
	PublicURL  string
	Secret     []byte
	AccessTTL  time.Duration
	RefreshTTL time.Duration
	// RegisterLimit caps dynamic client registrations per RegisterWindow across all callers
	// (default 10 per hour).
	RegisterLimit  int
	RegisterWindow time.Duration
	// MaxClients caps stored OAuth clients (default 100). At the cap, registration first purges
	// clients unused for state.UnusedClientAge, then answers 503 if still full.
	MaxClients int
	// Admins checks passwords; nil: a checker of its own. Pass the web admin's one to share limits.
	Admins *Admins
}

// Server is the authorization server and the bearer check of /mcp.
type Server struct {
	cfg    Config
	db     *state.DB
	codes  *codeStore
	admins *Admins
	regs   *limiter
	regMu  sync.Mutex // count and save of a registration
	now    func() time.Time
}

// New returns the server; cfg.Secret must not be empty.
func New(cfg Config, db *state.DB) *Server {
	if cfg.AccessTTL == 0 {
		cfg.AccessTTL = time.Hour
	}
	if cfg.RefreshTTL == 0 {
		cfg.RefreshTTL = 30 * 24 * time.Hour
	}
	if cfg.RegisterLimit == 0 {
		cfg.RegisterLimit = 10
	}
	if cfg.RegisterWindow == 0 {
		cfg.RegisterWindow = time.Hour
	}
	if cfg.MaxClients == 0 {
		cfg.MaxClients = 100
	}
	cfg.PublicURL = strings.TrimRight(cfg.PublicURL, "/")
	if cfg.Admins == nil {
		cfg.Admins = NewAdmins(db)
	}
	return &Server{cfg: cfg, db: db, codes: newCodeStore(), admins: cfg.Admins,
		regs: newLimiter(cfg.RegisterLimit, cfg.RegisterWindow), now: time.Now}
}

// Register mounts the OAuth endpoints, the well-known documents and /mcp (behind the bearer check).
func (s *Server) Register(mux *http.ServeMux, mcp http.Handler) {
	for _, p := range []string{ResourceMetadataPath, ResourceMetadataPath + MCPPath} {
		mux.HandleFunc("GET "+p, s.protectedResourceMetadata)
	}
	for _, p := range []string{
		"/.well-known/oauth-authorization-server", "/.well-known/oauth-authorization-server" + BasePath,
		"/.well-known/openid-configuration", BasePath + "/.well-known/oauth-authorization-server",
	} {
		mux.HandleFunc("GET "+p, s.authServerMetadata)
	}
	mux.HandleFunc("POST "+BasePath+"/register", s.register)
	mux.HandleFunc("GET "+BasePath+"/authorize", s.authorizePage)
	mux.HandleFunc("POST "+BasePath+"/authorize", s.authorizeSubmit)
	mux.HandleFunc("POST "+BasePath+"/token", s.token)
	mux.HandleFunc("POST "+BasePath+"/revoke", s.revoke)
	mux.Handle(MCPPath, s.challenge(s.Bearer(mcp)))
}

func (s *Server) issuer() string { return s.cfg.PublicURL + BasePath }

func (s *Server) protectedResourceMetadata(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=3600")
	writeJSON(w, http.StatusOK, map[string]any{
		"resource":                 s.cfg.PublicURL + MCPPath,
		"authorization_servers":    []string{s.issuer()},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "tablero MCP",
	})
}

func (s *Server) authServerMetadata(w http.ResponseWriter, _ *http.Request) {
	o := s.cfg.PublicURL
	w.Header().Set("Cache-Control", "public, max-age=3600")
	writeJSON(w, http.StatusOK, map[string]any{
		"issuer":                                s.issuer(),
		"authorization_endpoint":                o + BasePath + "/authorize",
		"token_endpoint":                        o + BasePath + "/token",
		"registration_endpoint":                 o + BasePath + "/register",
		"revocation_endpoint":                   o + BasePath + "/revoke",
		"response_types_supported":              []string{"code"},
		"response_modes_supported":              []string{"query"},
		"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported": []string{"none"},
		"code_challenge_methods_supported":      []string{"S256"},
		"scopes_supported":                      []string{"mcp"},
	})
}

// challenge adds the RFC 9728 WWW-Authenticate header to 401s of /mcp: the client's entry point
// into discovery.
func (s *Server) challenge(next http.Handler) http.Handler {
	header := `Bearer realm="tablero", resource_metadata="` + s.cfg.PublicURL + ResourceMetadataPath + `"`
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&challengeWriter{ResponseWriter: w, header: header}, r)
	})
}

type challengeWriter struct {
	http.ResponseWriter
	header string
}

func (w *challengeWriter) WriteHeader(code int) {
	if code == http.StatusUnauthorized {
		w.Header().Set("WWW-Authenticate", w.header)
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *challengeWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *challengeWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// --- identity -------------------------------------------------------------

// Identity is who calls /mcp: the admin, the session and the OAuth client.
type Identity struct {
	Login   string
	Name    string
	Session string
	Client  string // client name, else id
}

type ctxKey struct{}

// WithIdentity attaches id to ctx (tests and the bearer check).
func WithIdentity(ctx context.Context, id Identity) context.Context {
	return context.WithValue(ctx, ctxKey{}, id)
}

// FromContext returns the caller of /mcp.
func FromContext(ctx context.Context) (Identity, bool) {
	id, ok := ctx.Value(ctxKey{}).(Identity)
	return id, ok
}

type claims struct {
	SID string `json:"sid"`
	CID string `json:"cid"`
	jwt.RegisteredClaims
}

// Bearer admits requests with a valid access token of an active session of an enabled admin.
func (s *Server) Bearer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || raw == "" {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "missing bearer token"})
			return
		}
		id, err := s.verify(r.Context(), raw)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid token"})
			return
		}
		s.db.TouchSession(r.Context(), id.Session)
		next.ServeHTTP(w, r.WithContext(WithIdentity(r.Context(), id)))
	})
}

func (s *Server) verify(ctx context.Context, raw string) (Identity, error) {
	var c claims
	_, err := jwt.ParseWithClaims(raw, &c, func(*jwt.Token) (any, error) { return s.cfg.Secret, nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithAudience(audience), jwt.WithIssuer(s.issuer()),
		jwt.WithTimeFunc(s.now), jwt.WithExpirationRequired())
	if err != nil {
		return Identity{}, err
	}
	sess, err := s.db.Session(ctx, c.SID)
	if err != nil || !sess.Active(s.now()) || sess.Admin != c.Subject {
		return Identity{}, errors.New("session is not active")
	}
	a, err := s.db.Admin(ctx, sess.Admin)
	if err != nil || a.Disabled {
		return Identity{}, errors.New("admin is disabled")
	}
	client := sess.ClientName
	if client == "" {
		client = sess.ClientID
	}
	return Identity{Login: a.Login, Name: a.Name, Session: sess.ID, Client: client}, nil
}

func (s *Server) accessToken(sess state.Session) (string, error) {
	now := s.now()
	c := claims{SID: sess.ID, CID: sess.ClientID, RegisteredClaims: jwt.RegisteredClaims{
		Issuer: s.issuer(), Subject: sess.Admin, Audience: jwt.ClaimStrings{audience},
		IssuedAt: jwt.NewNumericDate(now), ExpiresAt: jwt.NewNumericDate(now.Add(s.cfg.AccessTTL)),
	}}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(s.cfg.Secret)
}

// --- helpers --------------------------------------------------------------

// randomToken returns n random bytes hex-encoded.
func randomToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

func hashToken(t string) string {
	sum := sha256.Sum256([]byte(t))
	return hex.EncodeToString(sum[:])
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// oauthError writes the RFC 6749 §5.2 error shape.
func oauthError(w http.ResponseWriter, status int, code, desc string) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, status, map[string]string{"error": code, "error_description": desc})
}

// --- authorization codes ----------------------------------------------------

const codeTTL = 2 * time.Minute

type authCode struct {
	clientID    string
	redirectURI string
	challenge   string
	login       string
	expires     time.Time
}

// codeStore keeps pending codes in memory: short-lived, single process.
type codeStore struct {
	mu    sync.Mutex
	codes map[string]authCode
}

func newCodeStore() *codeStore { return &codeStore{codes: map[string]authCode{}} }

func (s *codeStore) issue(c authCode, now time.Time) string {
	code := randomToken(32)
	if code == "" {
		return ""
	}
	c.expires = now.Add(codeTTL)
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, v := range s.codes {
		if now.After(v.expires) {
			delete(s.codes, k)
		}
	}
	s.codes[code] = c
	return code
}

// consume removes and returns the code: single use by construction.
func (s *codeStore) consume(code string, now time.Time) (authCode, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.codes[code]
	delete(s.codes, code)
	if !ok || now.After(c.expires) {
		return authCode{}, false
	}
	return c, true
}

// --- rate limits ------------------------------------------------------------

const (
	maxFails    = 5
	lockoutTime = 15 * time.Minute
)

// lockout locks a login for lockoutTime after maxFails wrong passwords.
type lockout struct {
	mu    sync.Mutex
	fails map[string]int
	until map[string]time.Time
}

func newLockout() *lockout { return &lockout{fails: map[string]int{}, until: map[string]time.Time{}} }

func (l *lockout) locked(login string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return now.Before(l.until[login])
}

func (l *lockout) fail(login string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.fails[login]++
	if l.fails[login] >= maxFails {
		l.until[login] = now.Add(lockoutTime)
		l.fails[login] = 0
	}
}

func (l *lockout) reset(login string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.fails, login)
	delete(l.until, login)
}

// limiter caps attempts across all callers (logins, registrations): n per fixed window.
type limiter struct {
	mu     sync.Mutex
	n      int
	window time.Duration
	start  time.Time
	count  int
}

func newLimiter(n int, window time.Duration) *limiter { return &limiter{n: n, window: window} }

func (l *limiter) allow(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.start) >= l.window {
		l.start, l.count = now, 0
	}
	l.count++
	return l.count <= l.n
}

// retryAfter is the time until the current window ends.
func (l *limiter) retryAfter(now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	return max(l.start.Add(l.window).Sub(now), 0)
}
