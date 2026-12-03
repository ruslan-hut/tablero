package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"regexp"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tablero/internal/oauth"
	"tablero/internal/state"
)

// LoginRe is the shape of an admin login.
var LoginRe = regexp.MustCompile(`^[a-z][a-z0-9._-]{1,31}$`)

type loginIn struct {
	Login string `json:"login" jsonschema:"admin login"`
}

type createAdminIn struct {
	Login string `json:"login" jsonschema:"new login: lowercase latin, digits, . _ -; 2–32 chars"`
	Name  string `json:"name,omitempty" jsonschema:"display name, used as the git author"`
}

type listSessionsIn struct {
	Login string `json:"login,omitempty" jsonschema:"only this admin's sessions"`
	All   bool   `json:"all,omitempty" jsonschema:"include revoked and expired sessions"`
}

type sessionIn struct {
	ID string `json:"id" jsonschema:"session id from list_sessions"`
}

func (t *Tools) addAdminTools(srv *mcp.Server) {
	add(srv, "list_admins", "Admins: login, name, disabled, created_at.",
		func(ctx context.Context, _ emptyIn) (any, error) {
			a, err := t.DB.Admins(ctx)
			return map[string]any{"admins": a}, err
		})
	add(srv, "create_admin", "Create an admin with a generated password, returned once — pass it to the person, it is not stored in clear. They sign in at /oauth/authorize; `tablero admin passwd` changes it.",
		func(ctx context.Context, in createAdminIn) (any, error) {
			if !LoginRe.MatchString(in.Login) {
				return nil, fmt.Errorf("login %q: lowercase latin, digits, . _ -; 2–32 chars", in.Login)
			}
			pw := oauth.NewPassword()
			hash, err := oauth.HashPassword(pw)
			if err != nil {
				return nil, err
			}
			err = t.DB.CreateAdmin(ctx, in.Login, in.Name, hash)
			t.audit(ctx, "create_admin", in.Login, "", err)
			if err != nil {
				return nil, err
			}
			return map[string]any{"login": in.Login, "password": pw}, nil
		})
	add(srv, "disable_admin", "Disable an admin and revoke all their sessions. The last active admin cannot be disabled.",
		func(ctx context.Context, in loginIn) (any, error) {
			a, err := t.DB.Admin(ctx, in.Login)
			if errors.Is(err, state.ErrNotFound) {
				return nil, fmt.Errorf("no admin %q", in.Login)
			}
			if err != nil {
				return nil, err
			}
			if a.Disabled {
				return nil, fmt.Errorf("%s is already disabled", in.Login)
			}
			if n, err := t.DB.ActiveAdmins(ctx); err != nil || n <= 1 {
				return nil, errors.New("cannot disable the last active admin")
			}
			err = t.DB.SetDisabled(ctx, in.Login, true)
			t.audit(ctx, "disable_admin", in.Login, "", err)
			if err != nil {
				return nil, err
			}
			return map[string]any{"login": in.Login, "disabled": true}, nil
		})
	add(srv, "list_sessions", "Sign-ins (OAuth sessions), newest first: id, admin, client, created, last used, expires, revoked. Active only unless all=true.",
		func(ctx context.Context, in listSessionsIn) (any, error) {
			s, err := t.DB.Sessions(ctx, in.Login, !in.All)
			if err != nil {
				return nil, err
			}
			id, _ := oauth.FromContext(ctx)
			return map[string]any{"current": id.Session, "sessions": s}, nil
		})
	add(srv, "revoke_session", "End a session: its access and refresh tokens stop working at once. Revoking the current one ends this connection.",
		func(ctx context.Context, in sessionIn) (any, error) {
			err := t.DB.RevokeSession(ctx, in.ID)
			if errors.Is(err, state.ErrNotFound) {
				err = fmt.Errorf("no active session %q", in.ID)
			}
			t.audit(ctx, "revoke_session", in.ID, "", err)
			if err != nil {
				return nil, err
			}
			return map[string]any{"id": in.ID, "revoked": true}, nil
		})
}
