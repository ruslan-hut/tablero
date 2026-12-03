package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAnalytics(t *testing.T) {
	tests := []struct {
		name, yaml string
		ok         bool
	}{
		{"empty", "", true},
		{"set", "analytics:\n  ga4_id: G-AB12CD34EF\n  gsc_verification: abcDEF_123-xyz\n", true},
		{"lowercase id", "analytics:\n  ga4_id: g-ab12cd34ef\n", false},
		{"ua id", "analytics:\n  ga4_id: UA-12345-1\n", false},
		{"id with quote", "analytics:\n  ga4_id: 'G-AB12\"x'\n", false},
		{"meta tag pasted", "analytics:\n  gsc_verification: '<meta name=\"google-site-verification\" content=\"x\">'\n", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "c.yml")
			if err := os.WriteFile(p, []byte("listen: \":0\"\n"+tt.yaml), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(p)
			if (err == nil) != tt.ok {
				t.Errorf("err %v, want ok=%v", err, tt.ok)
			}
		})
	}
}
