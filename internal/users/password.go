package users

import (
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"

	"golang.org/x/crypto/bcrypt"
)

// Password limits. bcrypt reads at most 72 bytes; a longer password would be cut silently.
const (
	MinPassword = 8
	MaxPassword = 72
)

// ErrWeakPassword is a password outside MinPassword..MaxPassword.
var ErrWeakPassword = errors.New("пароль — от 8 символов и не длиннее 72 байт")

// HashPassword returns the bcrypt hash of pw.
func HashPassword(pw string) (string, error) {
	if len([]rune(pw)) < MinPassword || len(pw) > MaxPassword {
		return "", ErrWeakPassword
	}
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(b), err
}

// CheckPassword compares pw with hash. Besides bcrypt it accepts the WordPress formats of imported
// users: phpass ($P$, $H$), WordPress 6.8+ ($wp$2y$…: bcrypt of base64 HMAC-SHA384) and plain MD5
// of very old accounts. legacy is true when the hash is not our bcrypt and should be replaced.
func CheckPassword(hash, pw string) (ok, legacy bool) {
	switch {
	case strings.HasPrefix(hash, "$2"):
		return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil, false
	case strings.HasPrefix(hash, "$wp$2"):
		mac := hmac.New(sha512.New384, []byte("wp-sha384"))
		mac.Write([]byte(pw))
		pre := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		return bcrypt.CompareHashAndPassword([]byte(hash[3:]), []byte(pre)) == nil, true
	case strings.HasPrefix(hash, "$P$"), strings.HasPrefix(hash, "$H$"):
		got := phpass(pw, hash)
		return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(hash)) == 1, true
	case len(hash) == 32 && isHex(hash):
		sum := md5.Sum([]byte(pw))
		return subtle.ConstantTimeCompare([]byte(hex.EncodeToString(sum[:])), []byte(strings.ToLower(hash))) == 1, true
	}
	return false, false
}

func isHex(s string) bool {
	_, err := hex.DecodeString(s)
	return err == nil
}

const itoa64 = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// phpass is the portable hash of the PHP password framework as WordPress used it: setting is the
// stored hash (its first 12 characters: id, cost, salt). Empty on a malformed setting.
func phpass(pw, setting string) string {
	if len(setting) < 12 {
		return ""
	}
	countLog2 := strings.IndexByte(itoa64, setting[3])
	if countLog2 < 7 || countLog2 > 30 {
		return ""
	}
	salt := setting[4:12]
	sum := md5.Sum([]byte(salt + pw))
	h := sum[:]
	for range 1 << countLog2 {
		s := md5.Sum(append(append([]byte{}, h...), pw...))
		h = s[:]
	}
	return setting[:12] + encode64(h)
}

// encode64 is phpass's own base64: little-endian groups, itoa64 alphabet.
func encode64(in []byte) string {
	var b strings.Builder
	n := len(in)
	for i := 0; i < n; {
		v := int(in[i])
		i++
		b.WriteByte(itoa64[v&0x3f])
		if i < n {
			v |= int(in[i]) << 8
		}
		b.WriteByte(itoa64[(v>>6)&0x3f])
		if i >= n {
			break
		}
		i++
		if i < n {
			v |= int(in[i]) << 16
		}
		b.WriteByte(itoa64[(v>>12)&0x3f])
		if i >= n {
			break
		}
		i++
		b.WriteByte(itoa64[(v>>18)&0x3f])
	}
	return b.String()
}

// dummyHash is compared against when the email is unknown, so a sign-in takes the same time
// whether the account exists or not.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("dummy password, never matches"), bcrypt.DefaultCost)
