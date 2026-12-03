package oauth

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
)

// TestLoginCSP checks that the hash in the CSP matches the <style> block the browser receives.
func TestLoginCSP(t *testing.T) {
	tests := []struct {
		name string
		d    formData
	}{
		{"form", formData{Client: "Claude", Redirect: "localhost", Hidden: map[string]string{"state": "x"}}},
		{"error", formData{Error: "неверный логин или пароль", Login: "<b>"}},
		{"fatal", formData{Error: "unknown client", Fatal: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			writePage(rec, 200, tt.d)
			css := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(rec.Body.String())
			if css == nil {
				t.Fatal("no <style>")
			}
			sum := sha256.Sum256([]byte(css[1]))
			csp := rec.Header().Get("Content-Security-Policy")
			if !strings.Contains(csp, "'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'") {
				t.Errorf("style hash not in CSP %q", csp)
			}
			if strings.Contains(csp, "unsafe-inline") || strings.Contains(csp, "form-action") {
				t.Errorf("CSP %q", csp)
			}
			if strings.Contains(rec.Body.String(), " style=\"") || strings.Contains(rec.Body.String(), "<script") {
				t.Error("inline style attribute or script: blocked by CSP")
			}
		})
	}
}
