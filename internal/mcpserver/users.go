package mcpserver

import (
	"context"
	"strconv"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tablero/internal/state"
)

type listUsersIn struct {
	Query  string `json:"query,omitempty" jsonschema:"part of the email or WordPress login"`
	Access string `json:"access,omitempty" jsonschema:"active (special access now) | expired (had it, ended) | none; empty: all"`
	Limit  int    `json:"limit,omitempty" jsonschema:"rows, default 100, max 500"`
}

type userIn struct {
	User string `json:"user" jsonschema:"user id or email"`
}

type grantIn struct {
	User  string `json:"user" jsonschema:"user id or email"`
	Until string `json:"until" jsonschema:"last day of access, YYYY-MM-DD (the access ends after that day, UTC)"`
}

type deleteUserIn struct {
	User    string `json:"user" jsonschema:"user id or email"`
	Confirm string `json:"confirm" jsonschema:"the user's email again: deletion cannot be undone"`
}

type downloadsIn struct {
	User  string `json:"user,omitempty" jsonschema:"only this user (id or email)"`
	File  string `json:"file,omitempty" jsonschema:"only this file path"`
	Limit int    `json:"limit,omitempty" jsonschema:"rows, default 100, max 1000"`
}

// userRow is a user as the tools show it, with the access state spelled out.
type userRow struct {
	state.User
	Access string `json:"access"`
}

func (t *Tools) row(u state.User) userRow { return userRow{User: u, Access: u.AccessState(t.now())} }

func (t *Tools) addUserTools(srv *mcp.Server) {
	if t.Users == nil {
		return
	}
	svc := t.Users
	add(srv, "list_users", "Site users (visitors with accounts, not admins), newest first: id, email, WordPress login, source (site|wp), confirmed, disabled, access (active|expired|none) and access_until, last sign-in.",
		func(ctx context.Context, in listUsersIn) (any, error) {
			us, err := svc.Users(ctx, state.UserFilter{Query: in.Query, Access: in.Access, Limit: in.Limit})
			if err != nil {
				return nil, err
			}
			rows := make([]userRow, len(us))
			for i, u := range us {
				rows[i] = t.row(u)
			}
			return map[string]any{"users": rows}, nil
		})
	add(srv, "get_user", "One site user with recent protected downloads.",
		func(ctx context.Context, in userIn) (any, error) {
			u, err := svc.Find(ctx, in.User)
			if err != nil {
				return nil, err
			}
			dl, err := svc.Downloads(ctx, u.ID, "", 20)
			if err != nil {
				return nil, err
			}
			return map[string]any{"user": t.row(u), "downloads": dl}, nil
		})
	// change runs op on the user of ref and records it in the audit log under tool.
	change := func(ctx context.Context, tool, ref, detail string, op func(id int64) (state.User, error)) (any, error) {
		u, err := svc.Find(ctx, ref)
		if err != nil {
			return nil, err
		}
		id := u.ID
		u, err = op(id)
		t.audit(ctx, tool, strings.TrimSpace(strconv.FormatInt(id, 10)+" "+detail), "", err)
		if err != nil {
			return nil, err
		}
		return map[string]any{"user": t.row(u)}, nil
	}
	add(srv, "grant_access", "Grant or extend the special access to «Простой учет» (full version downloads) until the end of a day. There is no online payment: the admin sets the date by hand.",
		func(ctx context.Context, in grantIn) (any, error) {
			return change(ctx, "grant_access", in.User, "until "+in.Until, func(id int64) (state.User, error) { return svc.GrantAccess(ctx, id, in.Until) })
		})
	add(srv, "revoke_access", "End the special access now (access_until becomes now, so the history shows it ended).",
		func(ctx context.Context, in userIn) (any, error) {
			return change(ctx, "revoke_access", in.User, "", func(id int64) (state.User, error) { return svc.RevokeAccess(ctx, id) })
		})
	add(srv, "disable_user", "Disable a site user: sign-in refused, sessions end at once, access does not work.",
		func(ctx context.Context, in userIn) (any, error) {
			return change(ctx, "disable_user", in.User, "", func(id int64) (state.User, error) { return svc.SetDisabled(ctx, id, true) })
		})
	add(srv, "enable_user", "Re-enable a disabled site user.",
		func(ctx context.Context, in userIn) (any, error) {
			return change(ctx, "enable_user", in.User, "", func(id int64) (state.User, error) { return svc.SetDisabled(ctx, id, false) })
		})
	add(srv, "delete_user", "Delete a site user with sessions, links and download records. Cannot be undone; confirm must repeat the email.",
		func(ctx context.Context, in deleteUserIn) (any, error) {
			u, err := svc.Find(ctx, in.User)
			if err != nil {
				return nil, err
			}
			err = svc.Delete(ctx, u.ID, in.Confirm)
			t.audit(ctx, "delete_user", strconv.FormatInt(u.ID, 10), "", err)
			if err != nil {
				return nil, err
			}
			return map[string]any{"deleted": u.ID}, nil
		})
	add(srv, "resend_confirmation", "Send a new email confirmation link to an unconfirmed user (the old link stops working).",
		func(ctx context.Context, in userIn) (any, error) {
			u, err := svc.Find(ctx, in.User)
			if err != nil {
				return nil, err
			}
			err = svc.ResendConfirmation(ctx, u.ID)
			t.audit(ctx, "resend_confirmation", strconv.FormatInt(u.ID, 10), "", err)
			if err != nil {
				return nil, err
			}
			return map[string]any{"sent": u.Email}, nil
		})
	add(srv, "downloads_log", "Downloads of protected files, newest first: time, user, file. Kept 90 days, no IP addresses.",
		func(ctx context.Context, in downloadsIn) (any, error) {
			var id int64
			if in.User != "" {
				u, err := svc.Find(ctx, in.User)
				if err != nil {
					return nil, err
				}
				id = u.ID
			}
			dl, err := svc.Downloads(ctx, id, in.File, in.Limit)
			return map[string]any{"downloads": dl}, err
		})
}
