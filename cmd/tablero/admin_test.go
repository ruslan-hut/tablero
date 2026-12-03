package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"tablero/internal/state"
)

func TestAdminCLI(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TABLERO_DATA_DIR", dir)
	tests := []struct {
		name  string
		args  []string
		stdin string
		code  int
		want  string
	}{
		{"usage", nil, "", 2, "usage: tablero admin"},
		{"create", []string{"create", "ruslan", "-name", "Руслан"}, "first-password\n", 0, "create ruslan: ok"},
		{"create повтор", []string{"create", "ruslan"}, "first-password\n", 1, "already exists"},
		{"короткий пароль", []string{"create", "bob"}, "short\n", 1, "shorter than 10"},
		{"плохой логин", []string{"create", "Bob Smith"}, "first-password\n", 1, "login"},
		{"флаги до команды", []string{"-name", "Второй", "create", "second"}, "second-password\n", 0, "create second: ok"},
		{"passwd", []string{"passwd", "ruslan"}, "new-password-1\n", 0, "passwd ruslan: ok"},
		{"passwd неизвестный", []string{"passwd", "nope"}, "new-password-1\n", 1, `no admin "nope"`},
		{"disable", []string{"disable", "second"}, "", 0, "disable second: ok"},
		{"enable", []string{"enable", "second"}, "", 0, "enable second: ok"},
		{"неизвестная команда", []string{"drop", "ruslan"}, "", 1, "unknown command"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			code := adminCmd(tt.args, strings.NewReader(tt.stdin), &out, &errb)
			if code != tt.code {
				t.Fatalf("code %d, want %d; stderr %s", code, tt.code, errb.String())
			}
			if got := out.String() + errb.String(); !strings.Contains(got, tt.want) {
				t.Errorf("output %q, want %q", got, tt.want)
			}
		})
	}
	db, err := state.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	a, err := db.Admin(context.Background(), "ruslan")
	if err != nil || a.Name != "Руслан" || a.Disabled {
		t.Fatalf("admin %+v %v", a, err)
	}
	if bcrypt.CompareHashAndPassword([]byte(a.PasswordHash), []byte("new-password-1")) != nil {
		t.Error("passwd did not change the password")
	}
	if s, _ := db.Admin(context.Background(), "second"); s.Name != "Второй" || s.Disabled {
		t.Errorf("second %+v", s)
	}
}
