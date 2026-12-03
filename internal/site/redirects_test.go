package site

import (
	"strings"
	"testing"
	"testing/fstest"
)

func redirectFS(redirects string, extra map[string]string) fstest.MapFS {
	post := func(slug, month string, id int) string {
		return "---\ntitle: \"" + slug + "\"\ndate: \"2010-" + month + "-01T10:00:00+02:00\"\nslug: \"" + slug + "\"\nwp_id: " +
			string(rune('0'+id)) + "\ncategories: [\"raznoe\"]\ndescription: \"d\"\n---\n\nтекст\n"
	}
	fsys := fstest.MapFS{
		"taxonomy.json":             {Data: []byte(`{"categories":[{"slug":"raznoe","name":"Разное"}],"tags":[{"slug":"go","name":"Go"}]}`)},
		"posts/2010/05/a.md":        {Data: []byte(post("a", "05", 1))},
		"pages/archive/versions.md": {Data: []byte("---\ntitle: \"История версий\"\ndate: \"2026-12-03T10:00:00+02:00\"\n---\n")},
	}
	if redirects != "" {
		fsys[RedirectsFile] = &fstest.MapFile{Data: []byte(redirects)}
	}
	for k, v := range extra {
		fsys[k] = &fstest.MapFile{Data: []byte(v)}
	}
	return fsys
}

func TestRedirects(t *testing.T) {
	news := func(body, post string) string {
		return "---\ntitle: \"N\"\ndate: \"2026-01-02\"\npost: \"" + post + "\"\n---\n\n" + body + "\n"
	}
	tests := []struct {
		name, redirects string
		extra           map[string]string
		wantErr         string
	}{
		{"нет файла", "", nil, ""},
		{"на страницу с якорем", `{"posts":[{"from":"/2010/04/b/","to":"/archive/versions/#simple-4-5","wp_id":2}]}`, nil, ""},
		{"на статью", `{"posts":[{"from":"/2010/04/b/","to":"/2010/05/a/"}]}`, nil, ""},
		{"на рубрику, тег, раздел", `{"posts":[{"from":"/2010/04/b/","to":"/archive/raznoe/"},{"from":"/2010/04/c/","to":"/archive/tag/go/"},{"from":"/2010/04/d/","to":"/files/"}]}`, nil, ""},
		{"на год, месяц, rss", `{"posts":[{"from":"/2010/04/b/","to":"/2010/"},{"from":"/2010/04/c/","to":"/2010/05/"},{"from":"/2010/04/d/","to":"/feed/"}]}`, nil, ""},
		{"на пустой месяц", `{"posts":[{"from":"/2010/04/b/","to":"/2010/04/"}]}`, nil, "нет такой страницы"},
		{"на черновик новости", `{"posts":[{"from":"/2010/04/b/","to":"/news/2026-01-03-d/"}]}`,
			map[string]string{"news/2026-01-03-d.md": "---\ntitle: \"D\"\ndate: \"2026-01-03\"\ndraft: true\n---\n\nт\n"}, "нет такой страницы"},
		{"статья на месте", `{"posts":[{"from":"/2010/05/a/","to":"/archive/versions/"}]}`, nil, "статья на месте"},
		{"нет цели", `{"posts":[{"from":"/2010/04/b/","to":"/archive/nope/"}]}`, nil, "нет такой страницы"},
		{"цель — снятая", `{"posts":[{"from":"/2010/04/b/","to":"/2010/04/c/"},{"from":"/2010/04/c/","to":"/archive/versions/"}]}`, nil, "цепочка"},
		{"петля", `{"posts":[{"from":"/2010/04/b/","to":"/2010/04/b/"}]}`, nil, "цепочка"},
		{"дважды", `{"posts":[{"from":"/2010/04/b/","to":"/files/"},{"from":"/2010/04/b/","to":"/files/"}]}`, nil, "дважды"},
		{"wp_id живой статьи", `{"posts":[{"from":"/2010/04/b/","to":"/files/","wp_id":1}]}`, nil, "wp_id 1"},
		{"не адрес статьи", `{"posts":[{"from":"/about/","to":"/files/"}]}`, nil, "не адрес статьи"},
		{"плохой якорь", `{"posts":[{"from":"/2010/04/b/","to":"/files/#a b"}]}`, nil, "якорь"},
		{"лишнее поле", `{"posts":[{"from":"/2010/04/b/","to":"/files/","x":1}]}`, nil, "unknown field"},
		{"ссылка на снятую в тексте", `{"posts":[{"from":"/2010/04/b/","to":"/files/"}]}`,
			map[string]string{"news/2026-01-02-n.md": news("[b](/2010/04/b/)", "/2010/05/a/")}, ""},
		{"post: новости на снятую", `{"posts":[{"from":"/2010/04/b/","to":"/files/"}]}`,
			map[string]string{"news/2026-01-02-n.md": news("т", "/2010/04/b/")}, "нет статьи /2010/04/b/"},
		{"страница на месте рубрики", "", map[string]string{"pages/archive/raznoe.md": "---\ntitle: \"R\"\ndate: \"2026-12-03T10:00:00+02:00\"\n---\n"}, "занят рубрикой"},
		{"страница в разделе", "", map[string]string{"pages/projects/x.md": "---\ntitle: \"R\"\ndate: \"2026-12-03T10:00:00+02:00\"\n---\n"}, "занят разделом"},
		{"страница глубже /archive/", "", map[string]string{"pages/archive/a/b.md": "---\ntitle: \"R\"\ndate: \"2026-12-03T10:00:00+02:00\"\n---\n"}, "только /archive/<имя>/"},
		{"рубрика tag", "", map[string]string{"taxonomy.json": `{"categories":[{"slug":"raznoe","name":"Разное"},{"slug":"tag","name":"T"}],"tags":[]}`}, "занятое имя"},
		{"рубрика без имени", "", map[string]string{"taxonomy.json": `{"categories":[{"slug":"raznoe","name":"Разное"},{"slug":"debug","name":""}],"tags":[]}`}, "нет name"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, err := LoadFS(redirectFS(tt.redirects, tt.extra), "c", Options{})
			if tt.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("err %v, want %q", err, tt.wantErr)
			}
			_ = s
		})
	}
}

func TestRemovedLookups(t *testing.T) {
	s, err := LoadFS(redirectFS(`{"posts":[{"from":"/2010/04/b/","to":"/archive/versions/","wp_id":2,"title":"B"}]}`,
		map[string]string{"news/2026-01-02-n.md": "---\ntitle: \"N\"\ndate: \"2026-01-02\"\n---\n\n[b](/2010/04/b/)\n"}), "c", Options{})
	if err != nil {
		t.Fatal(err)
	}
	if r, ok := s.RemovedPost("/2010/04/b/"); !ok || r.To != "/archive/versions/" {
		t.Errorf("RemovedPost %+v %v", r, ok)
	}
	if r, ok := s.RemovedByID(2); !ok || r.From != "/2010/04/b/" {
		t.Errorf("RemovedByID %+v %v", r, ok)
	}
	if _, ok := s.RemovedByID(0); ok {
		t.Error("RemovedByID(0)")
	}
	if refs := s.PostRefs("/2010/04/b/"); len(refs) != 1 || refs[0] != "/news/2026-01-02-n/" {
		t.Errorf("PostRefs %v", refs)
	}
	if ps := s.PagesUnder("/archive/"); len(ps) != 1 || ps[0].Path != "/archive/versions/" {
		t.Errorf("PagesUnder %v", ps)
	}
	if len(s.Posts) != 1 || s.Stats().Posts != 1 {
		t.Errorf("posts %d", len(s.Posts))
	}
}

func TestEncodeRedirects(t *testing.T) {
	b, err := EncodeRedirects(Redirects{Posts: []Removed{{From: "/2010/04/b/", To: "/archive/versions/", Title: "A & B"}}})
	if err != nil {
		t.Fatal(err)
	}
	want := "{\n  \"posts\": [\n    {\n      \"from\": \"/2010/04/b/\",\n      \"to\": \"/archive/versions/\",\n      \"title\": \"A & B\"\n    }\n  ]\n}\n"
	if string(b) != want {
		t.Fatalf("got\n%s", b)
	}
	if b, _ := EncodeRedirects(Redirects{}); string(b) != "{\n  \"posts\": []\n}\n" {
		t.Fatalf("empty: %s", b)
	}
}
