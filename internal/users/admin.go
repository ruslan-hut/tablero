package users

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"tablero/internal/state"
)

// The operations of the admins on site users, shared by the MCP tools and the web admin. Each
// re-reads the user, so the checks see the current state.

// Find returns the user of an id or an email.
func (s *Service) Find(ctx context.Context, ref string) (state.User, error) {
	ref = strings.TrimSpace(ref)
	var u state.User
	var err error
	if id, perr := strconv.ParseInt(ref, 10, 64); perr == nil {
		u, err = s.db.UserByID(ctx, id)
	} else {
		u, err = s.db.UserByEmail(ctx, ref)
	}
	if errors.Is(err, state.ErrNotFound) {
		return state.User{}, fmt.Errorf("no user %q", ref)
	}
	return u, err
}

func (s *Service) byID(ctx context.Context, id int64) (state.User, error) {
	u, err := s.db.UserByID(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return state.User{}, fmt.Errorf("no user %d", id)
	}
	return u, err
}

// GrantAccess grants or extends the special access until the end of day (YYYY-MM-DD, UTC).
func (s *Service) GrantAccess(ctx context.Context, id int64, day string) (state.User, error) {
	u, err := s.byID(ctx, id)
	if err != nil {
		return state.User{}, err
	}
	d, err := time.Parse(time.DateOnly, strings.TrimSpace(day))
	if err != nil {
		return state.User{}, fmt.Errorf("until %q: YYYY-MM-DD", day)
	}
	until := d.Add(24*time.Hour - time.Second)
	if !until.After(s.now()) {
		return state.User{}, fmt.Errorf("until %s is in the past", day)
	}
	if err := s.db.SetAccessUntil(ctx, u.ID, until); err != nil {
		return state.User{}, err
	}
	u.AccessUntil = until
	return u, nil
}

// RevokeAccess ends the special access now: access_until becomes now, so the history shows it ended.
func (s *Service) RevokeAccess(ctx context.Context, id int64) (state.User, error) {
	u, err := s.byID(ctx, id)
	if err != nil {
		return state.User{}, err
	}
	if !u.HasAccess(s.now()) {
		return state.User{}, fmt.Errorf("%s has no active access", u.Email)
	}
	now := s.now().UTC().Truncate(time.Second)
	if err := s.db.SetAccessUntil(ctx, u.ID, now); err != nil {
		return state.User{}, err
	}
	u.AccessUntil = now
	return u, nil
}

// SetDisabled disables (sign-in refused, sessions end at once) or re-enables a user.
func (s *Service) SetDisabled(ctx context.Context, id int64, disabled bool) (state.User, error) {
	u, err := s.byID(ctx, id)
	if err != nil {
		return state.User{}, err
	}
	if u.Disabled == disabled {
		return state.User{}, fmt.Errorf("%s: disabled is already %v", u.Email, disabled)
	}
	if err := s.db.SetUserDisabled(ctx, u.ID, disabled); err != nil {
		return state.User{}, err
	}
	u.Disabled = disabled
	return u, nil
}

// Delete removes a user with sessions, links and download records; confirm must repeat the email.
func (s *Service) Delete(ctx context.Context, id int64, confirm string) error {
	u, err := s.byID(ctx, id)
	if err != nil {
		return err
	}
	if !strings.EqualFold(strings.TrimSpace(confirm), u.Email) {
		return errors.New("confirm must be the user's email")
	}
	return s.db.DeleteUser(ctx, u.ID)
}

// Users lists users for the admins, newest first.
func (s *Service) Users(ctx context.Context, f state.UserFilter) ([]state.User, error) {
	return s.db.Users(ctx, f, s.now())
}

// Downloads lists protected downloads, newest first; userID or file narrow it when set.
func (s *Service) Downloads(ctx context.Context, userID int64, file string, limit int) ([]state.Download, error) {
	return s.db.Downloads(ctx, userID, file, limit)
}

// RenameDownloads moves the download log of a renamed archive file to its new path.
func (s *Service) RenameDownloads(ctx context.Context, old, to string) error {
	return s.db.RenameDownloads(ctx, old, to)
}
