package users

import "testing"

func TestCheckPassword(t *testing.T) {
	bc, err := HashPassword("secret123")
	if err != nil {
		t.Fatal(err)
	}
	// Reference hashes from WordPress PHP (local stand): class-phpass PasswordHash(8, true) and wp_hash_password 6.8.
	tests := []struct {
		name, hash, pw string
		ok, legacy     bool
	}{
		{"bcrypt", bc, "secret123", true, false},
		{"bcrypt, wrong", bc, "secret124", false, false},
		{"phpass", "$P$BPBuqsPt4m.gY6MfnlCPzaEI6aIF9U0", "secret123", true, true},
		{"phpass, utf-8", "$P$BRB9La0bjGxE1TNSKgWUmM.O0pYr541", "пароль-ё", true, true},
		{"phpass, short", "$P$BAdkgeusuutdnZBvszSAIjAr./8H4h1", "x", true, true},
		{"phpass, wrong", "$P$BPBuqsPt4m.gY6MfnlCPzaEI6aIF9U0", "secret12", false, true},
		{"phpass, broken", "$P$B", "secret123", false, true},
		{"wp 6.8", "$wp$2y$05$MIY66Is2DNwzfCKxzrVxpOzAM49OX2O/sFhzsIBZpCGfae.b6Quxe", "secret123", true, true},
		{"wp 6.8, wrong", "$wp$2y$05$MIY66Is2DNwzfCKxzrVxpOzAM49OX2O/sFhzsIBZpCGfae.b6Quxe", "Secret123", false, true},
		{"md5", "5ebe2294ecd0e0f08eab7690d2a6ee69", "secret", true, true},
		{"unknown", "plain", "plain", false, false},
		{"empty", "", "", false, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ok, legacy := CheckPassword(tt.hash, tt.pw)
			if ok != tt.ok || (ok && legacy != tt.legacy) {
				t.Errorf("ok %v legacy %v, want %v %v", ok, legacy, tt.ok, tt.legacy)
			}
		})
	}
}

func TestHashPasswordLimits(t *testing.T) {
	for _, pw := range []string{"", "1234567", string(make([]byte, 73))} {
		if _, err := HashPassword(pw); err != ErrWeakPassword {
			t.Errorf("%q: %v", pw, err)
		}
	}
	if _, err := HashPassword("пароль12"); err != nil {
		t.Error(err)
	}
}
