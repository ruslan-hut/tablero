package mcpserver

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestFileTools(t *testing.T) {
	e := newEnv(t)
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	tests := []struct {
		name, tool string
		args       map[string]any
		wantErr    string
		want       string
	}{
		{"add", "add_file", map[string]any{"path": "conf/a.cf", "title": "A", "data": b64("config"), "wp_id": 8}, "", `"access":"registered"`},
		{"add again", "add_file", map[string]any{"path": "conf/a.cf", "title": "A", "data": b64("x")}, "overwrite", ""},
		{"overwrite keeps fields", "add_file", map[string]any{"path": "conf/a.cf", "data": b64("config2"), "overwrite": true}, "", `"wp_id":8`},
		{"manifest", "add_file", map[string]any{"path": "manifest.json", "title": "A", "data": b64("x")}, "not manifest.json", ""},
		{"dot segment", "add_file", map[string]any{"path": "sub/.git/config", "title": "A", "data": b64("x")}, "no dot segments", ""},
		{"bad access", "add_file", map[string]any{"path": "b.cf", "title": "B", "data": b64("x"), "access": "vip"}, "access", ""},
		{"same wp_id", "add_file", map[string]any{"path": "b.cf", "title": "B", "data": b64("x"), "wp_id": 8}, "wp_id 8", ""},
		{"public", "add_file", map[string]any{"path": "b.txt", "title": "B", "data": b64("x"), "access": "public"}, "", `"href":"/files/b.txt"`},
		{"update", "update_file", map[string]any{"path": "conf/a.cf", "access": "simple", "version": "25.2.0"}, "", `"access":"simple"`},
		{"update unknown", "update_file", map[string]any{"path": "nope", "title": "x"}, "no file", ""},
		{"list simple", "list_files", map[string]any{"access": "simple"}, "", `"total":1`},
		{"verify", "verify_files", nil, "", `"ok":true`},
		{"rename taken", "rename_file", map[string]any{"path": "conf/a.cf", "to": "b.txt"}, "already in the archive", ""},
		{"rename", "rename_file", map[string]any{"path": "conf/a.cf", "to": "conf/prostoy-uchet.cf"}, "", `"moved_from":["conf/a.cf"],"path":"conf/prostoy-uchet.cf"`},
		{"rename keeps wp_id", "list_files", map[string]any{"access": "simple"}, "", `"wp_id":8`},
		{"add at a former path", "add_file", map[string]any{"path": "conf/a.cf", "title": "A", "data": b64("x")}, "redirects to conf/prostoy-uchet.cf", ""},
		{"delete", "delete_file", map[string]any{"path": "b.txt"}, "", `"deleted":"b.txt"`},
		{"list", "list_files", nil, "", `"total":1`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, msg := e.call(t, tt.tool, tt.args)
			if tt.wantErr != "" {
				if !strings.Contains(msg, tt.wantErr) {
					t.Fatalf("error %q, want %q", msg, tt.wantErr)
				}
				return
			}
			if msg != "" {
				t.Fatal(msg)
			}
			b, _ := json.Marshal(out)
			if got := string(b); !strings.Contains(got, tt.want) {
				t.Errorf("%s, want %s", got, tt.want)
			}
		})
	}
	// Files never land in the content git repo.
	if out := e.repo.Git(e.repo.Clone, "ls-files"); strings.Contains(out, "conf/a.cf") || strings.Contains(out, "manifest.json") {
		t.Errorf("archive in the content git: %s", out)
	}
}
