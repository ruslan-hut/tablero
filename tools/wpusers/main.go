// Command wpusers moves the WordPress users who ever had the paid access («Простой учет», plugin
// Expire User: a non-empty _expire_user_date) from the stand database wp_orig straight into the
// tablero SQLite. Login, email, the WordPress password hash (checked and replaced by bcrypt at the
// first sign-in) and the end of the access are taken; the email counts as confirmed (WordPress
// sent the password to it). Existing emails are left alone, so a second run adds nothing.
//
// Personal data stays in the database: nothing is written to git, dump/ or the output, which has
// counts only.
//
//	docker compose -f compose.wp.yml up -d
//	go run ./tools/wpusers -data data          # -n: dry run
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"time"

	"tablero/internal/state"
	"tablero/internal/users"
)

const query = `SELECT JSON_OBJECT('login', u.user_login, 'email', u.user_email, 'pass', u.user_pass,
	'registered', DATE_FORMAT(u.user_registered, '%Y-%m-%dT%H:%i:%sZ'), 'expire', m.meta_value)
FROM wp_users u JOIN wp_usermeta m ON m.user_id = u.ID AND m.meta_key = '_expire_user_date' AND m.meta_value <> ''
ORDER BY u.ID`

type wpUser struct {
	Login      string `json:"login"`
	Email      string `json:"email"`
	Pass       string `json:"pass"`
	Registered string `json:"registered"`
	Expire     string `json:"expire"`
}

func main() {
	data := flag.String("data", "data", "tablero data_dir (SQLite)")
	compose := flag.String("compose", "compose.wp.yml", "compose file of the WordPress stand")
	dry := flag.Bool("n", false, "dry run: read and check, write nothing")
	flag.Parse()

	rows, err := read(*compose)
	if err != nil {
		log.Fatal(err)
	}
	var db *state.DB
	if !*dry {
		if db, err = state.Open(*data); err != nil {
			log.Fatal(err)
		}
		defer db.Close()
	}
	ctx := context.Background()
	now := time.Now()
	var added, exists, bad, active int
	for _, r := range rows {
		u, err := convert(r)
		if err != nil {
			bad++
			continue
		}
		if u.HasAccess(now) {
			active++
		}
		if *dry {
			added++
			continue
		}
		if _, err := db.CreateUser(ctx, u); errors.Is(err, state.ErrEmailTaken) {
			exists++
			continue
		} else if err != nil {
			log.Fatal(err)
		}
		added++
	}
	verb := "added"
	if *dry {
		verb = "would add"
	}
	fmt.Printf("wpusers: %d in WordPress with paid access history; %s %d, already there %d, skipped (bad email or hash) %d; access active now %d\n",
		len(rows), verb, added, exists, bad, active)
}

// convert checks one WordPress row and makes the tablero user.
func convert(r wpUser) (state.User, error) {
	email, err := users.NormalizeEmail(r.Email)
	if err != nil {
		return state.User{}, err
	}
	if !wpHash(r.Pass) {
		return state.User{}, errors.New("unknown hash format")
	}
	reg, err := time.Parse(time.RFC3339, r.Registered)
	if err != nil {
		return state.User{}, err
	}
	var exp int64
	if _, err := fmt.Sscan(r.Expire, &exp); err != nil || exp <= 0 {
		return state.User{}, errors.New("bad _expire_user_date")
	}
	return state.User{
		Email: email, Login: r.Login, PasswordHash: r.Pass, Source: state.SourceWP,
		ConfirmedAt: reg, AccessUntil: time.Unix(exp, 0).UTC(), CreatedAt: reg,
	}, nil
}

// wpHash reports whether users.CheckPassword knows the format.
func wpHash(h string) bool {
	return strings.HasPrefix(h, "$P$") || strings.HasPrefix(h, "$H$") || strings.HasPrefix(h, "$wp$2") ||
		strings.HasPrefix(h, "$2") || (len(h) == 32 && strings.Trim(strings.ToLower(h), "0123456789abcdef") == "")
}

// read runs the query in the stand's db container; one JSON object per line.
func read(compose string) ([]wpUser, error) {
	cmd := exec.Command("docker", "compose", "-f", compose, "exec", "-T", "db",
		"mariadb", "--default-character-set=utf8mb4", "-uwp", "-pwp", "-N", "-B", "--raw", "wp_orig", "-e", query)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("mariadb (is the stand up? docker compose -f %s up -d): %w: %s", compose, err, strings.TrimSpace(stderr.String()))
	}
	var rows []wpUser
	sc := bufio.NewScanner(bytes.NewReader(out))
	sc.Buffer(make([]byte, 0, 1<<16), 1<<20)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var u wpUser
		if err := json.Unmarshal(line, &u); err != nil {
			return nil, errors.New("bad row from mariadb")
		}
		rows = append(rows, u)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		fmt.Fprintln(os.Stderr, "wpusers: no users with _expire_user_date")
	}
	return rows, nil
}
