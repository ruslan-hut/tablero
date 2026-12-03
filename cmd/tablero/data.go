package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"tablero/internal/config"
	"tablero/internal/files"
	"tablero/internal/state"
)

const usersUsage = `usage: tablero users <export|import> [-conf config.yml] ...

  export -out users.json [-source wp]   users of one source (wp: moved from WordPress) to a file, mode 0600
  import -in users.json                 add them to this server's database; existing emails are left alone

The file holds emails and password hashes: copy it with scp, delete it after the import, never commit it.
Sessions, links, OAuth clients, statistics and the audit log are not exported.
`

// userRecord is one user in the transfer file: only what the account needs, no sessions.
type userRecord struct {
	Email        string    `json:"email"`
	Login        string    `json:"login,omitempty"`
	PasswordHash string    `json:"password_hash"`
	Source       string    `json:"source"`
	ConfirmedAt  time.Time `json:"confirmed_at,omitzero"`
	Disabled     bool      `json:"disabled,omitempty"`
	AccessUntil  time.Time `json:"access_until,omitzero"`
	CreatedAt    time.Time `json:"created_at"`
}

// usersCmd moves site users between databases (local → server) without dev leftovers.
func usersCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usersUsage)
		return 2
	}
	cmd := args[0]
	fs := flag.NewFlagSet("users", flag.ContinueOnError)
	fs.SetOutput(stderr)
	conf := fs.String("conf", "", "config.yml")
	out := fs.String("out", "", "export: file to write")
	in := fs.String("in", "", "import: file to read")
	source := fs.String("source", state.SourceWP, "export: only users of this source (wp | site | all)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	cfg, err := config.Load(*conf)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	db, err := state.Open(cfg.DataDir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	defer db.Close()
	ctx := context.Background()
	switch {
	case cmd == "export" && *out != "":
		n, err := exportUsers(ctx, db, *source, *out)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "users export: %d users (source %s) → %s\n", n, *source, *out)
	case cmd == "import" && *in != "":
		added, exist, err := importUsers(ctx, db, *in)
		if err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		fmt.Fprintf(stdout, "users import: added %d, already there %d\n", added, exist)
	default:
		fmt.Fprint(stderr, usersUsage)
		return 2
	}
	return 0
}

func exportUsers(ctx context.Context, db *state.DB, source, out string) (int, error) {
	us, err := db.Users(ctx, state.UserFilter{Limit: 500}, time.Now())
	if err != nil {
		return 0, err
	}
	recs := []userRecord{}
	for _, u := range us {
		if source != "all" && u.Source != source {
			continue
		}
		recs = append(recs, userRecord{Email: u.Email, Login: u.Login, PasswordHash: u.PasswordHash, Source: u.Source,
			ConfirmedAt: u.ConfirmedAt, Disabled: u.Disabled, AccessUntil: u.AccessUntil, CreatedAt: u.CreatedAt})
	}
	if len(us) == 500 {
		return 0, errors.New("more than 500 users: export in parts is not supported")
	}
	b, err := json.MarshalIndent(recs, "", "  ")
	if err != nil {
		return 0, err
	}
	return len(recs), os.WriteFile(out, append(b, '\n'), 0o600)
}

func importUsers(ctx context.Context, db *state.DB, in string) (added, exist int, err error) {
	b, err := os.ReadFile(in)
	if err != nil {
		return 0, 0, err
	}
	var recs []userRecord
	if err := json.Unmarshal(b, &recs); err != nil {
		return 0, 0, fmt.Errorf("%s: %w", in, err)
	}
	for i, r := range recs {
		if r.Email == "" || r.PasswordHash == "" {
			return added, exist, fmt.Errorf("%s: record %d: email and password_hash are required", in, i+1)
		}
		_, err := db.CreateUser(ctx, state.User{Email: r.Email, Login: r.Login, PasswordHash: r.PasswordHash, Source: r.Source,
			ConfirmedAt: r.ConfirmedAt, Disabled: r.Disabled, AccessUntil: r.AccessUntil, CreatedAt: r.CreatedAt})
		switch {
		case errors.Is(err, state.ErrEmailTaken):
			exist++
		case err != nil:
			return added, exist, err
		default:
			added++
		}
	}
	return added, exist, nil
}

// filesCmd checks the download archive of the config's data_dir: `tablero files verify`.
func filesCmd(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] != "verify" {
		fmt.Fprintln(stderr, "usage: tablero files verify [-conf config.yml]   size and sha256 of every archive file")
		return 2
	}
	fs := flag.NewFlagSet("files", flag.ContinueOnError)
	fs.SetOutput(stderr)
	conf := fs.String("conf", "", "config.yml")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	cfg, err := config.Load(*conf)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	dir := filepath.Join(cfg.DataDir, "files")
	st, err := files.Open(dir)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 1
	}
	bad := 0
	for _, c := range st.Verify() {
		fmt.Fprintf(stdout, "%-10s %s %s\n", c.Status, c.Path, c.Detail)
		if c.Status != "ok" {
			bad++
		}
	}
	fmt.Fprintf(stdout, "files verify: %d files in %s, %d problems\n", len(st.List()), dir, bad)
	if bad > 0 {
		return 1
	}
	return 0
}
