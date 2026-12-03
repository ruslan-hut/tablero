package site

import "testing"

func TestLinksFile(t *testing.T) {
	tests := []struct {
		html string
		want bool
	}{
		{`<a href="/files/conf/a.cf">x</a>`, true},
		{`<a href="https://programmer.com.ua/files/conf/a.cf#top">`, true},
		{`текст /files/conf/a.cf`, true},
		{`<a href="/files/conf/a.cf.bak">`, false},
		{`<a href="/files/conf/a.cf2">`, false},
		{`<a href="/files/conf/a.cf/x"> и <a href="/files/conf/a.cf">`, true},
		{`<a href="/files/">`, false},
	}
	for _, tt := range tests {
		if got := linksFile(tt.html, "conf/a.cf"); got != tt.want {
			t.Errorf("%s: %v", tt.html, got)
		}
	}
}
