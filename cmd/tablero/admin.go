package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"golang.org/x/term"

	"tablero/internal/config"
	"tablero/internal/mcpserver"
	"tablero/internal/oauth"
	"tablero/internal/state"
)

const adminUsage = `usage: tablero admin <create|passwd|disable|enable> <login> [-conf config.yml] [-name "Display Name"]

  create   new admin; password asked twice (or one line on stdin)
  passwd   new password for an admin
  disable  admin can no longer sign in; their sessions are revoked
  enable   undo disable
`

// adminCmd manages admins in the SQLite of the config's data_dir. The first admin can only be made here.
func adminCmd(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var cmd, login string
	if len(args) >= 2 && !strings.HasPrefix(args[0], "-") && !strings.HasPrefix(args[1], "-") {
		cmd, login, args = args[0], args[1], args[2:]
	}
	fs := flag.NewFlagSet("admin", flag.ContinueOnError)
	fs.SetOutput(stderr)
	conf := fs.String("conf", "", "config.yml")
	name := fs.String("name", "", "display name (create)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if cmd == "" && fs.NArg() >= 2 {
		cmd, login = fs.Arg(0), fs.Arg(1)
	}
	if cmd == "" || login == "" {
		fmt.Fprint(stderr, adminUsage)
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
	if err := runAdmin(context.Background(), db, cmd, login, *name, stdin, stderr); err != nil {
		fmt.Fprintln(stderr, "tablero admin:", err)
		return 1
	}
	fmt.Fprintf(stdout, "%s %s: ok\n", cmd, login)
	return 0
}

func runAdmin(ctx context.Context, db *state.DB, cmd, login, name string, stdin io.Reader, prompt io.Writer) error {
	switch cmd {
	case "create":
		if !mcpserver.LoginRe.MatchString(login) {
			return fmt.Errorf("login %q: lowercase latin, digits, . _ -; 2–32 chars", login)
		}
		if _, err := db.Admin(ctx, login); err == nil {
			return fmt.Errorf("admin %s already exists", login)
		}
		hash, err := askPassword(stdin, prompt)
		if err != nil {
			return err
		}
		return db.CreateAdmin(ctx, login, name, hash)
	case "passwd":
		if _, err := db.Admin(ctx, login); err != nil {
			return notFound(login, err)
		}
		hash, err := askPassword(stdin, prompt)
		if err != nil {
			return err
		}
		return db.SetPassword(ctx, login, hash)
	case "disable", "enable":
		return notFound(login, db.SetDisabled(ctx, login, cmd == "disable"))
	}
	return fmt.Errorf("unknown command %q\n%s", cmd, adminUsage)
}

func notFound(login string, err error) error {
	if errors.Is(err, state.ErrNotFound) {
		return fmt.Errorf("no admin %q", login)
	}
	return err
}

// askPassword reads the password twice without echo on a terminal, else one line from stdin.
func askPassword(stdin io.Reader, prompt io.Writer) (string, error) {
	var pw string
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(prompt, "password: ")
		a, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(prompt)
		if err != nil {
			return "", err
		}
		fmt.Fprint(prompt, "again: ")
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(prompt)
		if err != nil {
			return "", err
		}
		if string(a) != string(b) {
			return "", errors.New("passwords differ")
		}
		pw = string(a)
	} else {
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		pw = strings.TrimRight(line, "\r\n")
	}
	return oauth.HashPassword(pw)
}
