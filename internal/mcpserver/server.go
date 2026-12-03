// Package mcpserver is the admins' MCP endpoint (/mcp): content of the site (news, projects, posts,
// media, files), admins and their sessions, site users and their special access, diagnostics. Every changing tool writes through
// store.Store (validate → commit → push) and leaves an audit entry.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tablero/internal/files"
	"tablero/internal/oauth"
	"tablero/internal/state"
	"tablero/internal/store"
	"tablero/internal/users"
	"tablero/internal/web"
)

// Limits bound uploads.
type Limits struct {
	MediaBytes int64
	FileBytes  int64
}

// Tools holds what the tools work on.
type Tools struct {
	Store   *store.Store
	DB      *state.DB
	Links   func() []web.BrokenLink
	Version string
	Started time.Time
	Limits  Limits
	// Users is the site accounts; nil leaves the user tools out.
	Users *users.Service
	// Files is the download archive; nil leaves the file tools out.
	Files *files.Store
	// Now is the clock; tests fix it.
	Now func() time.Time
}

func (t *Tools) now() time.Time {
	if t.Now != nil {
		return t.Now()
	}
	return time.Now()
}

// NewHandler returns the stateless streamable-HTTP MCP handler; mount it behind oauth.Server.Bearer.
func NewHandler(t *Tools) http.Handler {
	return logRequests(noProxyBuffering(mcp.NewStreamableHTTPHandler(
		func(*http.Request) *mcp.Server { return NewServer(t) },
		// DisableLocalhostProtection: a reverse proxy forwards with the public Host header, which the
		// SDK's DNS-rebinding guard rejects; the route is behind the bearer check anyway.
		&mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true, DisableLocalhostProtection: true},
	)))
}

// noProxyBuffering tells nginx not to buffer the response. subscriptions/listen is an SSE stream
// that stays open for the client's session; behind TLS a buffering nginx holds its first event
// (the acknowledgement the client waits for) and the client gives up after ~30 s.
func noProxyBuffering(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Accel-Buffering", "no")
		next.ServeHTTP(w, r)
	})
}

const instructions = "tablero is the admin side of programmer.com.ua: a hub of the owner's projects, project news and the " +
	"archive of the old WordPress blog. Content is Markdown with `key: <JSON>` front matter in a git repo; every change is " +
	"validated as a whole site, committed under your admin login and pushed. News you create is a draft (hidden on the site) " +
	"until set_draft draft=false. Closed-source projects (source: closed, always for android) must not link to code (no repos, no github.com). Texts on the site are Russian, " +
	"short, without marketing; never put client names, server domains or IPs, tokens into content. Site users (visitors " +
	"with accounts) are separate from admins: their emails are personal data — do not copy them into content or commits."

// NewServer registers all tools on a new MCP server.
func NewServer(t *Tools) *mcp.Server {
	srv := mcp.NewServer(&mcp.Implementation{Name: "tablero", Title: "tablero admin", Version: t.Version},
		&mcp.ServerOptions{Instructions: instructions})
	t.addContentTools(srv)
	t.addArchiveTools(srv)
	t.addFileTools(srv)
	t.addAdminTools(srv)
	t.addUserTools(srv)
	t.addDiagTools(srv)
	return srv
}

// add registers a tool whose result is returned as JSON. A returned error reaches the agent as a
// tool error.
func add[In any](srv *mcp.Server, name, desc string, f func(context.Context, In) (any, error)) {
	mcp.AddTool(srv, &mcp.Tool{Name: name, Description: desc},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			id, _ := oauth.FromContext(ctx)
			out, err := f(ctx, in)
			if err != nil {
				log.Printf("mcp.call tool=%s admin=%s client=%q error=%q", name, id.Login, id.Client, err)
				return nil, nil, err
			}
			log.Printf("mcp.call tool=%s admin=%s client=%q", name, id.Login, id.Client)
			return nil, out, nil
		})
}

// write commits the changes build returns (built from the clone under the store's lock) as the
// caller and records the call in the audit log.
func (t *Tools) write(ctx context.Context, tool, object string, build func(fs.FS) ([]store.Change, error)) (store.WriteResult, error) {
	id, ok := oauth.FromContext(ctx)
	if !ok {
		return store.WriteResult{}, errors.New("no caller identity")
	}
	res, err := t.Store.Update(ctx, store.Author{Login: id.Login, Name: id.Name}, tool+": "+object, build)
	t.audit(ctx, tool, object, res.Commit, err)
	return res, err
}

func (t *Tools) audit(ctx context.Context, tool, object, commit string, err error) {
	id, _ := oauth.FromContext(ctx)
	t.DB.Record(ctx, state.AuditEntry{Admin: id.Login, Client: id.Client, Tool: tool, Object: object, Commit: commit}, err)
}

// --- shared input helpers ---------------------------------------------------

var slugRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,79}$`)

func checkSlug(what, s string) error {
	if !slugRe.MatchString(s) {
		return fmt.Errorf("%s %q: lowercase latin letters, digits and '-', up to 80 chars", what, s)
	}
	return nil
}

// parseSince reads "24h", "7d", "30d" or YYYY-MM-DD; empty is 7 days.
func parseSince(s string, now time.Time) (time.Time, error) {
	switch {
	case s == "":
		return now.Add(-7 * 24 * time.Hour), nil
	case strings.HasSuffix(s, "d"):
		n, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err != nil || n <= 0 {
			return time.Time{}, fmt.Errorf("since %q: use 24h, 7d or YYYY-MM-DD", s)
		}
		return now.Add(-time.Duration(n) * 24 * time.Hour), nil
	}
	if d, err := time.ParseDuration(s); err == nil && d > 0 {
		return now.Add(-d), nil
	}
	t, err := time.Parse(time.DateOnly, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("since %q: use 24h, 7d or YYYY-MM-DD", s)
	}
	return t, nil
}

func clamp(n, def, hi int) int {
	if n <= 0 {
		return def
	}
	return min(n, hi)
}
