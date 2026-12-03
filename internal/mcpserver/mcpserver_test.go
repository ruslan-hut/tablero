package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"tablero/internal/files"
	"tablero/internal/oauth"
	"tablero/internal/state"
	"tablero/internal/store"
	"tablero/internal/testutil"
	"tablero/internal/users"
	"tablero/internal/web"
)

type env struct {
	repo  *testutil.Repo
	store *store.Store
	db    *state.DB
	sess  *mcp.ClientSession
	box   *outbox
	files *files.Store
	web   *web.Server
}

func newEnv(t *testing.T) *env {
	t.Helper()
	r := testutil.NewRepo(t)
	st, err := store.Open(context.Background(), store.Config{Dir: r.Clone, Remote: "origin", Branch: "main", Push: true})
	if err != nil {
		t.Fatal(err)
	}
	db, err := state.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := db.CreateAdmin(context.Background(), "ruslan", "Руслан", "x"); err != nil {
		t.Fatal(err)
	}
	if err := db.CreateAdmin(context.Background(), "second", "", "x"); err != nil {
		t.Fatal(err)
	}
	pages, err := web.New(st.Site, web.Options{Content: r.Clone})
	if err != nil {
		t.Fatal(err)
	}
	archive, err := files.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	box := &outbox{}
	now := func() time.Time { return time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC) }
	tools := &Tools{Store: st, DB: db, Links: pages.BrokenLinks, Version: "test", Started: time.Now(),
		Users: users.New(db, box, users.Config{PublicURL: "https://example.test", Now: now}), Files: archive,
		Limits: Limits{MediaBytes: 1 << 10, FileBytes: 1 << 10},
		Now:    func() time.Time { return time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC) }}
	id := oauth.Identity{Login: "ruslan", Name: "Руслан", Session: "s1", Client: "test"}
	h := NewHandler(tools)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h.ServeHTTP(w, r.WithContext(oauth.WithIdentity(r.Context(), id)))
	}))
	t.Cleanup(ts.Close)
	c := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	sess, err := c.Connect(context.Background(), &mcp.StreamableClientTransport{Endpoint: ts.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	return &env{repo: r, store: st, db: db, sess: sess, box: box, files: archive, web: pages}
}

// call runs a tool and returns its JSON result, or the tool error text.
func (e *env) call(t *testing.T, name string, args map[string]any) (map[string]any, string) {
	t.Helper()
	res, err := e.sess.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	text := ""
	if len(res.Content) > 0 {
		if tc, ok := res.Content[0].(*mcp.TextContent); ok {
			text = tc.Text
		}
	}
	if res.IsError {
		return nil, text
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatalf("%s: result %q: %v", name, text, err)
	}
	return out, ""
}

var png = base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR"))

func TestContentTools(t *testing.T) {
	const news = "news/2026-01-02-x-v1.md"
	tests := []struct {
		name    string
		tool    string
		args    map[string]any
		wantErr string
		// file must contain want ("" — file must be gone) after a successful write
		file, want string
	}{
		{"create_news", "create_news", map[string]any{"date": "2026-11-20", "name": "x-v2", "title": "X 2.0", "project": "x", "body": "Вышла 2.0."},
			"", "news/2026-11-20-x-v2.md", "draft: true"},
		{"create_news без проекта в базе", "create_news", map[string]any{"name": "y", "title": "Y", "project": "nope", "body": "т"},
			"нет проекта nope", "", ""},
		{"create_news повтор", "create_news", map[string]any{"date": "2026-01-02", "name": "x-v1", "title": "T", "body": "т"},
			"already exists", "", ""},
		{"update_news", "update_news", map[string]any{"slug": "2026-01-02-x-v1", "body": "Новый текст."}, "", news, "Новый текст."},
		{"update_news битая статья", "update_news", map[string]any{"slug": "2026-01-02-x-v1", "post": "/2020/01/nope/"}, "нет статьи", "", ""},
		{"set_draft", "set_draft", map[string]any{"slug": "2026-01-02-x-v1", "draft": false}, "", news, "project: \"x\"\n---"},
		{"set_draft уже", "set_draft", map[string]any{"slug": "2026-01-02-x-v1", "draft": true}, "already has draft=true", "", ""},
		{"delete_news", "delete_news", map[string]any{"slug": "2026-01-02-x-v1"}, "", news, ""},
		{"create_project", "create_project", map[string]any{"slug": "app", "title": "App", "kind": "android", "summary": "s", "since": 2020,
			"status": "active", "body": "## Что делает\n\nВсё."}, "", "projects/app.md", `kind: "android"`},
		{"create_project android с github", "create_project", map[string]any{"slug": "app", "title": "App", "kind": "android", "summary": "s",
			"since": 2020, "status": "active", "body": "[код](https://github.com/x/y)"}, "github.com", "", ""},
		{"update_project", "update_project", map[string]any{"slug": "x", "stack": []string{"Go", "SQLite"}}, "", "projects/x.md", `stack: ["Go", "SQLite"]`},
		{"update_project неверный kind", "update_project", map[string]any{"slug": "x", "kind": "web"}, "kind", "", ""},
		{"delete_project с новостями", "delete_project", map[string]any{"slug": "x"}, "нет проекта x", "", ""},
		{"create_post", "create_post", map[string]any{"date": "2026-11-22T10:00:00+02:00", "slug": "b", "title": "B", "categories": []string{"raznoe"},
			"description": "d", "body": "Текст."}, "", "posts/2026/11/b.md", `date: "2026-11-22T10:00:00+02:00"`},
		{"create_post неизвестная рубрика", "create_post", map[string]any{"slug": "b", "title": "B", "categories": []string{"nope"}, "description": "d", "body": "т"},
			"нет рубрики nope", "", ""},
		{"update_post", "update_post", map[string]any{"path": "/2025/03/a/", "title": "A2"}, "", "posts/2025/03/a.md", `modified: "2026-11-22T12:00:00Z"`},
		{"delete_post со ссылкой из проекта", "delete_post", map[string]any{"path": "/2025/03/a/"}, "нет статьи /2025/03/a/", "", ""},
		{"update_page", "update_page", map[string]any{"path": "/about/en/", "body": "New text."}, "", "pages/about/en.md", "modified: \"2026-11-22T12:00:00Z\""},
		{"update_page пустой title", "update_page", map[string]any{"path": "/about/en/", "title": ""}, "title", "", ""},
		{"update_page нет страницы", "update_page", map[string]any{"path": "/nope/", "body": "x"}, "does not exist", "", ""},
		{"update_page кривой адрес", "update_page", map[string]any{"path": "/../x/", "body": "x"}, "page path", "", ""},
		{"create_page", "create_page", map[string]any{"path": "/archive/versions/", "title": "История версий"}, "", "pages/archive/versions.md",
			"title: \"История версий\"\ndate: \"2026-11-22T14:00:00+02:00\"\n---\n"},
		{"create_page на месте рубрики", "create_page", map[string]any{"path": "/archive/raznoe/", "title": "R"}, "занят рубрикой", "", ""},
		{"create_page в разделе", "create_page", map[string]any{"path": "/projects/v/", "title": "R"}, "занят разделом", "", ""},
		{"create_page повтор", "create_page", map[string]any{"path": "/about/en/", "title": "R"}, "already exists", "", ""},
		{"create_page без title", "create_page", map[string]any{"path": "/v/", "title": " "}, "title is required", "", ""},
		{"create_category", "create_category", map[string]any{"slug": "debug", "name": "debug"}, "", "taxonomy.json",
			"{\n  \"categories\": [\n    {\n      \"slug\": \"raznoe\",\n      \"name\": \"Разное\"\n    },\n    {\n      \"slug\": \"debug\",\n      \"name\": \"debug\"\n    }\n  ],\n  \"tags\": []\n}\n"},
		{"create_category повтор", "create_category", map[string]any{"slug": "raznoe", "name": "R"}, "already exists", "", ""},
		{"create_category tag", "create_category", map[string]any{"slug": "tag", "name": "T"}, "занятое имя", "", ""},
		{"create_category без имени", "create_category", map[string]any{"slug": "debug", "name": " "}, "name is required", "", ""},
		{"update_category", "update_category", map[string]any{"slug": "raznoe", "name": "Всякое", "description": "о разном"}, "", "taxonomy.json",
			"\"name\": \"Всякое\",\n      \"description\": \"о разном\""},
		{"update_category нет рубрики", "update_category", map[string]any{"slug": "nope", "name": "N"}, "no rubric nope", "", ""},
		{"delete_post с to, ссылка из проекта", "delete_post", map[string]any{"path": "/2025/03/a/", "to": "/archive/versions/"}, "нет статьи /2025/03/a/", "", ""},
		{"upload_media", "upload_media", map[string]any{"path": "projects/x/s.png", "data": png}, "", "media/projects/x/s.png", "PNG"},
		{"upload_media не картинка", "upload_media", map[string]any{"path": "x.png", "data": base64.StdEncoding.EncodeToString([]byte("<svg/>"))}, "content is", "", ""},
		{"upload_media svg", "upload_media", map[string]any{"path": "x.svg", "data": png}, "only .png", "", ""},
		{"upload_media больше лимита", "upload_media", map[string]any{"path": "big.png", "data": base64.StdEncoding.EncodeToString(make([]byte, 2<<10))}, "larger than", "", ""},
		{"upload_media в .git", "upload_media", map[string]any{"path": ".git/x.png", "data": png}, "relative path", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newEnv(t)
			before := e.repo.RemoteLog()
			out, errText := e.call(t, tt.tool, tt.args)
			audit, _ := e.db.AuditLog(context.Background(), "", tt.tool, 1)
			if tt.wantErr != "" {
				if !strings.Contains(errText, tt.wantErr) {
					t.Fatalf("error %q, want %q (result %v)", errText, tt.wantErr, out)
				}
				if got := e.repo.RemoteLog(); len(got) != len(before) {
					t.Error("remote changed")
				}
				if st := e.repo.Git(e.repo.Clone, "status", "--porcelain"); st != "" {
					t.Errorf("working tree changed:\n%s", st)
				}
				for name, body := range testutil.Files {
					if testutil.Read(t, e.repo.Clone, name) != body {
						t.Errorf("%s changed", name)
					}
				}
				return
			}
			if errText != "" {
				t.Fatalf("error %q", errText)
			}
			if out["pushed"] != true || out["commit"] == "" {
				t.Fatalf("result %v", out)
			}
			log := e.repo.RemoteLog()
			if len(log) != len(before)+1 || !strings.HasPrefix(log[0], tt.tool+": ") {
				t.Errorf("remote log %v", log)
			}
			if got := e.repo.RemoteAuthor(); got != "Руслан <ruslan@tablero>" {
				t.Errorf("author %q", got)
			}
			got := testutil.Read(t, e.repo.Clone, tt.file)
			if tt.want == "" && got != "" || tt.want != "" && !strings.Contains(got, tt.want) {
				t.Errorf("%s:\n%s\nwant %q", tt.file, got, tt.want)
			}
			if len(audit) != 1 || audit[0].Admin != "ruslan" || audit[0].Client != "test" || audit[0].Commit != out["commit"] || audit[0].Error != "" {
				t.Errorf("audit %+v", audit)
			}
		})
	}
}

func TestReadTools(t *testing.T) {
	e := newEnv(t)
	tests := []struct {
		tool string
		args map[string]any
		want string
	}{
		{"list_news", map[string]any{"drafts": "only"}, `"slug":"2026-01-02-x-v1"`},
		{"get_news", map[string]any{"slug": "2026-01-02-x-v1"}, `"body":"Вышла 1.0.\n"`},
		{"list_projects", nil, `"slug":"x"`},
		{"get_project", map[string]any{"slug": "x"}, `"repos":["https://github.com/ruslan-hut/x"]`},
		{"list_posts", map[string]any{"search": "a"}, `"path":"/2025/03/a/"`},
		{"get_post", map[string]any{"path": "/2025/03/a/"}, `"wp_id":1`},
		{"list_pages", nil, `"path":"/about/en/"`},
		{"get_page", map[string]any{"path": "/about/en/"}, `"body":"About text.\n"`},
		{"validate", nil, `"ok":true`},
		{"reload", map[string]any{"pull": true}, `"news":1`},
		{"list_files", nil, `"total":0`},
		{"verify_files", nil, `"ok":true`},
		{"status", map[string]any{"fetch": true}, `"ahead":0`},
		{"broken_links", nil, `"total":0`},
		{"list_admins", nil, `"login":"second"`},
		{"not_found_top", map[string]any{"since": "24h"}, `"paths":[]`},
		{"request_stats", map[string]any{"since": "2026-11-01"}, `"stats":[]`},
		{"errors_tail", nil, `"errors":[]`},
		{"audit_log", nil, `"tool":"reload"`},
	}
	for _, tt := range tests {
		t.Run(tt.tool, func(t *testing.T) {
			out, errText := e.call(t, tt.tool, tt.args)
			if errText != "" {
				t.Fatalf("error %q", errText)
			}
			b, _ := json.Marshal(out)
			if !strings.Contains(string(b), tt.want) {
				t.Errorf("%s\nwant %s", b, tt.want)
			}
		})
	}
}

func TestAdminTools(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	out, errText := e.call(t, "create_admin", map[string]any{"login": "third", "name": "Третий"})
	if errText != "" || len(out["password"].(string)) < 16 {
		t.Fatalf("create_admin: %v %q", out, errText)
	}
	if _, errText := e.call(t, "create_admin", map[string]any{"login": "third"}); !strings.Contains(errText, "already exists") {
		t.Errorf("duplicate: %q", errText)
	}
	if _, errText := e.call(t, "create_admin", map[string]any{"login": "Bad Login"}); !strings.Contains(errText, "login") {
		t.Errorf("bad login: %q", errText)
	}
	now := time.Now().UTC()
	if err := e.db.CreateSession(ctx, state.Session{ID: "s2", Admin: "second", ClientID: "c", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, "h2"); err != nil {
		t.Fatal(err)
	}
	if err := e.db.CreateSession(ctx, state.Session{ID: "s3", Admin: "third", ClientID: "c", CreatedAt: now, ExpiresAt: now.Add(time.Hour)}, "h3"); err != nil {
		t.Fatal(err)
	}
	if out, _ := e.call(t, "list_sessions", nil); len(out["sessions"].([]any)) != 2 {
		t.Errorf("sessions %v", out)
	}
	if _, errText := e.call(t, "revoke_session", map[string]any{"id": "s2"}); errText != "" {
		t.Errorf("revoke: %q", errText)
	}
	if _, errText := e.call(t, "revoke_session", map[string]any{"id": "s2"}); !strings.Contains(errText, "no active session") {
		t.Errorf("revoke twice: %q", errText)
	}
	if _, errText := e.call(t, "disable_admin", map[string]any{"login": "third"}); errText != "" {
		t.Errorf("disable: %q", errText)
	}
	if s, _ := e.db.Session(ctx, "s3"); s.RevokedAt.IsZero() {
		t.Error("disable_admin left the session active")
	}
	if _, errText := e.call(t, "disable_admin", map[string]any{"login": "second"}); errText != "" {
		t.Errorf("disable second: %q", errText)
	}
	if _, errText := e.call(t, "disable_admin", map[string]any{"login": "ruslan"}); !strings.Contains(errText, "last active admin") {
		t.Errorf("last admin: %q", errText)
	}
	audit, _ := e.db.AuditLog(ctx, "ruslan", "", 50)
	tools := map[string]int{}
	for _, a := range audit {
		tools[a.Tool]++
	}
	if tools["create_admin"] != 2 || tools["revoke_session"] != 2 || tools["disable_admin"] != 2 {
		t.Errorf("audit %v", tools)
	}
}

// TestConcurrentAddFile: read-modify-write of the manifest happens under the store's lock.
func TestConcurrentAddFile(t *testing.T) {
	e := newEnv(t)
	errs := make(chan string, 4)
	for i := range 4 {
		go func() {
			_, errText := e.call(t, "add_file", map[string]any{"path": fmt.Sprintf("f%d.bin", i), "title": "F",
				"data": base64.StdEncoding.EncodeToString([]byte{byte(i)})})
			errs <- errText
		}()
	}
	for range 4 {
		if e := <-errs; e != "" {
			t.Error(e)
		}
	}
	out, _ := e.call(t, "list_files", nil)
	if out["total"] != float64(4) {
		t.Errorf("manifest has %v files, want 4", out["total"])
	}
}

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		in   string
		want time.Time
		err  bool
	}{
		{"", now.Add(-7 * 24 * time.Hour), false},
		{"24h", now.Add(-24 * time.Hour), false},
		{"30d", now.Add(-30 * 24 * time.Hour), false},
		{"2026-11-01", time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC), false},
		{"week", time.Time{}, true},
		{"-1d", time.Time{}, true},
	}
	for _, tt := range tests {
		got, err := parseSince(tt.in, now)
		if (err != nil) != tt.err || !got.Equal(tt.want) {
			t.Errorf("parseSince(%q) = %v, %v", tt.in, got, err)
		}
	}
}
