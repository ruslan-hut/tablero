package main

import (
	"strings"
	"testing"
)

func TestToMarkdown(t *testing.T) {
	sc := shortcodes{wpfb: map[int]string{3: "Сервис"}, drain: map[int]string{3: "zagruzka_doc_excel.rar"}}
	link := func(u string, img bool) string {
		return strings.Replace(u, "http://programmer.com.ua/wp-content/uploads/", "/media/", 1)
	}
	tests := []struct {
		name, src, want string
	}{
		{"абзацы и br в классике", "строка 1\nстрока 2\n\nабзац", "строка 1\\\nстрока 2\n\nабзац"},
		{"блоки Gutenberg без br", "<!-- wp:paragraph -->\n<p>a\nb</p>\n<!-- /wp:paragraph -->", "a b"},
		{"blockquote с переводами строк", "<blockquote>USE [DB]\nGO</blockquote>", "> USE \\[DB\\]\\\n> GO"},
		{"pre без autop и с <тегами> 1С", "<pre>Если А<Б Тогда\n\n  <Справочник></pre>", "```\nЕсли А<Б Тогда\n\n  <Справочник>\n```"},
		{"многострочный code → блок", "текст\n<code>Строка1\nСтрока2</code>", "текст\n\n```\nСтрока1\nСтрока2\n```"},
		{"code внутри pre не двоится", "<pre class=\"wp-block-code\"><code>&lt;a>\nb</code></pre>", "```\n<a>\nb\n```"},
		{"caption → картинка и подпись", `[caption id="attachment_1" width="300"]<a href="http://programmer.com.ua/wp-content/uploads/a.png"><img src="http://programmer.com.ua/wp-content/uploads/a-300x200.png" alt="A" /></a> Подпись[/caption]`,
			"[![A](/media/a-300x200.png)](/media/a.png)\n\n*Подпись*"},
		{"скрытый _mcePaste выброшен", `<div id="_mcePaste" style="position: absolute; left: -10000px;">дубль</div>текст`, "текст"},
		{"реклама выброшена", `<ins class="adsbygoogle" data-ad-slot="1"></ins><script>(adsbygoogle = window.adsbygoogle || []).push({});</script>после`, "после"},
		{"gist → ссылка", `<script src="https://gist.github.com/u/abc123.js"></script>`, "Код: [gist abc123](https://gist.github.com/u/abc123)"},
		{"drain и wpfilebase", "Файл: [drain file 3 url].\n\n[wpfilebase tag=file id=3 /]", "Файл: [zagruzka_doc_excel.rar](/files/#drainhole-3).\n\n[Скачать: Сервис](/files/#wpfb-3)"},
		{"экранирование и начало строки", "1. не список *звёздочка* [скобки]", "1\\. не список \\*звёздочка\\* \\[скобки\\]"},
		{"списки", "<ul>\n<li>раз</li>\n<li>два<ul><li>вложенный</li></ul></li>\n</ul>", "- раз\n- два\n  - вложенный"},
		{"strong с пробелами по краям", "a<strong> b </strong>c", "a **b** c"},
		{"пиксель-счётчик выброшен", `текст<img src="http://x/spacer.gif" width="1" height="1" />`, "текст"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var warns []string
			got, _ := toMarkdown(tt.src, sc, link, func(f string, a ...any) { warns = append(warns, f) })
			if got != tt.want {
				t.Errorf("got\n%s\nwant\n%s\nwarns %v", got, tt.want, warns)
			}
		})
	}
}
