package markdown

import (
	"errors"
	"strings"
	"testing"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
	feedtext "github.com/andr-235/familyspace/core/internal/feed/text"
	"github.com/yuin/goldmark/ast"
	gmtext "github.com/yuin/goldmark/text"
)

func markdownCode(t *testing.T, err error) feederr.Code {
	t.Helper()
	var typed *feederr.Error
	if !errors.As(err, &typed) {
		t.Fatalf("ожидалась feederr-ошибка, получено %T: %v", err, err)
	}
	return typed.Code
}

func TestAllowedHTML(t *testing.T) {
	cases := []struct {
		name   string
		source string
		html   string
	}{
		{"абзац", "текст", "<p>текст</p>"},
		{"перенос", "первая\nвторая", "<p>первая<br>вторая</p>"},
		{"жирный", "**жирный**", "<p><strong>жирный</strong></p>"},
		{"курсив", "*курсив*", "<p><em>курсив</em></p>"},
		{"подчёркивание", "++текст++", "<p><u>текст</u></p>"},
		{"маркированный список", "- один\n- два", "<ul>\n<li>один</li>\n<li>два</li>\n</ul>"},
		{"нумерованный список", "1. один\n2. два", "<ol>\n<li>один</li>\n<li>два</li>\n</ol>"},
		{"цитата", "> цитата", "<blockquote>\n<p>цитата</p>\n</blockquote>"},
		{
			"ссылка",
			"[метка](https://example.com/path)",
			`<p><a href="https://example.com/path" rel="nofollow noopener noreferrer ugc" target="_blank">метка</a></p>`,
		},
		{
			"autolink",
			"<https://example.com>",
			`<p><a href="https://example.com" rel="nofollow noopener noreferrer ugc" target="_blank">https://example.com</a></p>`,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			result, err := Process(test.source, feedtext.Post)
			if err != nil {
				t.Fatalf("ошибка: %v", err)
			}
			if result.HTML != test.html {
				t.Fatalf("HTML = %q, ожидался %q", result.HTML, test.html)
			}
		})
	}
}

func TestNestedFormattingAndBlocks(t *testing.T) {
	source := "**Семейный отпуск**\n\n> цитата с *курсивом*\n\n- Поездка на море\n- ++Купить билеты++\n\n[Наш маршрут](https://example.com/private-path)"
	result, err := Process(source, feedtext.Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	wantHTML := `<p><strong>Семейный отпуск</strong></p>` + "\n" +
		`<blockquote>` + "\n" + `<p>цитата с <em>курсивом</em></p>` + "\n" + `</blockquote>` + "\n" +
		`<ul>` + "\n" + `<li>Поездка на море</li>` + "\n" + `<li><u>Купить билеты</u></li>` + "\n" + `</ul>` + "\n" +
		`<p><a href="https://example.com/private-path" rel="nofollow noopener noreferrer ugc" target="_blank">Наш маршрут</a></p>`
	if result.HTML != wantHTML {
		t.Fatalf("HTML = %q, ожидался %q", result.HTML, wantHTML)
	}
	wantText := "Семейный отпуск\n\nцитата с курсивом\n\nПоездка на море\nКупить билеты\n\nНаш маршрут"
	if result.SearchText != wantText {
		t.Fatalf("search_text = %q, ожидался %q", result.SearchText, wantText)
	}
}

func TestNestedLists(t *testing.T) {
	result, err := Process("- один\n  - вложенный\n- два", feedtext.Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	if !strings.Contains(result.HTML, "<ul>") || strings.Count(result.HTML, "<ul>") != 2 {
		t.Fatalf("вложенный список не отрендерен: %q", result.HTML)
	}
	if !strings.Contains(result.HTML, "<li>один<ul>") {
		t.Fatalf("структура вложенного списка неверна: %q", result.HTML)
	}
}

func TestUnsupportedNodesRejected(t *testing.T) {
	cases := map[string]string{
		"raw HTML":       `<script>alert(1)</script>`,
		"HTML block":     `<div>block</div>`,
		"img HTML":       `<img src=x onerror=alert(1)>`,
		"Markdown image": `![alt](https://example.com/image.png)`,
		"heading":        "# Заголовок",
		"code span":      "`code`",
		"code block":     "```\ncode\n```",
		"thematic break": "---",
		"link reference": "[x]: https://example.com",
	}
	for name, source := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := Process(source, feedtext.Post); err == nil {
				t.Fatal("неподдерживаемый узел принят")
			} else if markdownCode(t, err) != feederr.UnsupportedFormatting {
				t.Fatalf("код = %s, ожидался unsupported_formatting", markdownCode(t, err))
			}
		})
	}
}

func TestUnsafeLinksRejected(t *testing.T) {
	cases := []struct {
		name   string
		source string
	}{
		{"javascript", "[x](javascript:alert(1))"},
		{"javascript case", "[x](JaVaScRiPt:alert(1))"},
		{"javascript autolink", "<javascript:alert(1)>"},
		{"data", "[x](data:text/html;base64,PHNjcmlwdD4=)"},
		{"vbscript", "[x](vbscript:msgbox(1))"},
		{"file", "[x](file:///etc/passwd)"},
		{"relative", "[x](/relative/path)"},
		{"relative bare", "[x](relative/path)"},
		{"protocol-relative", "[x](//example.com/path)"},
		{"missing host", "[x](https://)"},
		{"empty host slash", "[x](https:///path)"},
		{"space in host", "[x](<https://exa mple.com>)"},
		{"control character", "[x](https://example.com/\x01)"},
		{"narrow space", "[x](https://example.com/\u00a0path)"},
		{"entity scheme", "[x](javascript&#58;alert(1))"},
		{"entity colon", "[x](javascript&colon;alert(1))"},
		{"ftp autolink", "<ftp://example.com/file>"},
		{"mailto autolink", "<user@example.com>"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			result, err := Process(test.source, feedtext.Post)
			if err == nil {
				t.Fatalf("небезопасная ссылка принята: %q", result.HTML)
			}
			if code := markdownCode(t, err); code != feederr.UnsafeLink {
				t.Fatalf("код = %s, ожидался стабильный unsafe_link", code)
			}
		})
	}
}

func TestSafeLinksAndEscaping(t *testing.T) {
	cases := []struct {
		name   string
		source string
		part   string
	}{
		{"http", "[x](http://example.com)", `href="http://example.com"`},
		{"uppercase scheme", "[x](HTTPS://EXAMPLE.COM)", `href="HTTPS://EXAMPLE.COM"`},
		{"query ampersand", "[x](https://example.com/?a=1&b=2)", `href="https://example.com/?a=1&amp;b=2"`},
		{"nested label", "[**жирная** *метка*](https://example.com)", `<strong>жирная</strong> <em>метка</em>`},
		{"quote escaped", "[x](https://example.com/\"onmouseover=\"alert(1))", `&#34;onmouseover=&#34;`},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			result, err := Process(test.source, feedtext.Post)
			if err != nil {
				t.Fatalf("ошибка: %v", err)
			}
			if !strings.Contains(result.HTML, test.part) {
				t.Fatalf("HTML %q не содержит %q", result.HTML, test.part)
			}
			if strings.Contains(result.HTML, `href="https://example.com/"onmouseover`) {
				t.Fatalf("кавычка не экранирована: %q", result.HTML)
			}
		})
	}
}

func TestUnderlineExtension(t *testing.T) {
	cases := []struct {
		name   string
		source string
		html   string
		text   string
	}{
		{"простое", "++текст++", "<p><u>текст</u></p>", "текст"},
		{"жирный внутри", "++**жирный**++", "<p><u><strong>жирный</strong></u></p>", "жирный"},
		{"курсив внутри", "++*курсив*++", "<p><u><em>курсив</em></u></p>", "курсив"},
		{"экранированное", `\++текст\++`, "<p>++текст++</p>", "++текст++"},
		{"незакрытое", "++текст", "<p>++текст</p>", "++текст"},
		{"соседние", "++a++ ++b++", "<p><u>a</u> <u>b</u></p>", "a b"},
		{"пустая конструкция", "++++", "<p>++++</p>", "++++"},
		{"три плюса", "+++текст+++", "<p>+++текст+++</p>", "+++текст+++"},
		{"плюс после закрытия", "++a+++", "<p>++a+++</p>", "++a+++"},
		{"пробелы внутри", "++ ++", "<p>++ ++</p>", "++ ++"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			result, err := Process(test.source, feedtext.Post)
			if err != nil {
				t.Fatalf("ошибка: %v", err)
			}
			if result.HTML != test.html {
				t.Fatalf("HTML = %q, ожидался %q", result.HTML, test.html)
			}
			if result.SearchText != test.text {
				t.Fatalf("search_text = %q, ожидался %q", result.SearchText, test.text)
			}
		})
	}
}

func TestUnderlineRejectsHTMLInjection(t *testing.T) {
	for _, source := range []string{
		"++<script>alert(1)</script>++",
		"++<img src=x onerror=alert(1)>++",
	} {
		if _, err := Process(source, feedtext.Post); err == nil {
			t.Fatalf("HTML внутри подчёркивания принят: %q", source)
		}
	}
}

func TestSearchTextProjection(t *testing.T) {
	source := "**Семейный отпуск**\n\n- Поездка на море\n- ++Купить билеты++\n\n[Наш маршрут](https://example.com/private-path)"
	result, err := Process(source, feedtext.Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	want := "Семейный отпуск\n\nПоездка на море\nКупить билеты\n\nНаш маршрут"
	if result.SearchText != want {
		t.Fatalf("search_text = %q, ожидался %q", result.SearchText, want)
	}
	if strings.Contains(result.SearchText, "private-path") || strings.Contains(result.SearchText, "https://") {
		t.Fatalf("скрытый URL попал в search_text: %q", result.SearchText)
	}
}

func TestSearchTextKeepsDisplayedURL(t *testing.T) {
	result, err := Process("[https://example.com/path](https://example.com/path)", feedtext.Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	if !strings.Contains(result.SearchText, "https://example.com/path") {
		t.Fatalf("отображаемый URL удалён: %q", result.SearchText)
	}
}

func TestSearchTextDoesNotMergeWords(t *testing.T) {
	cases := map[string]string{
		"**foo**bar":  "foobar",
		"foo **bar**": "foo bar",
		"++a++b":      "ab",
	}
	for source, want := range cases {
		result, err := Process(source, feedtext.Post)
		if err != nil {
			t.Fatalf("ошибка: %v", err)
		}
		if result.SearchText != want {
			t.Fatalf("%q: search_text = %q, ожидался %q", source, result.SearchText, want)
		}
	}
}

func TestAutolinkAddressExcludedFromSearchText(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{"только autolink", "<https://example.com/path>", ""},
		{"autolink между словами", "до <https://example.com/path> после", "до  после"},
		{"autolink без пробелов", "до<https://example.com/path>после", "до после"},
		{"два autolink подряд", "а<https://one.example><https://two.example>б", "а б"},
		{"autolink внутри emphasis", "а *<https://example.com/path>* б", "а  б"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			result, err := Process(test.source, feedtext.Post)
			if err != nil {
				t.Fatalf("ошибка: %v", err)
			}
			if result.SearchText != test.want {
				t.Fatalf("search_text = %q, ожидался %q", result.SearchText, test.want)
			}
			for _, fragment := range []string{"https://", "example.com", "one.example", "two.example"} {
				if strings.Contains(result.SearchText, fragment) {
					t.Fatalf("адрес autolink попал в search_text: %q", result.SearchText)
				}
			}
		})
	}
}

func TestAutolinkStillRenderedSafely(t *testing.T) {
	result, err := Process("до <https://example.com/path> после", feedtext.Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	want := `<p>до <a href="https://example.com/path" rel="nofollow noopener noreferrer ugc" target="_blank">https://example.com/path</a> после</p>`
	if result.HTML != want {
		t.Fatalf("HTML = %q, ожидался %q", result.HTML, want)
	}
}

func TestPlainURLLikeTextPreservedInSearchText(t *testing.T) {
	source := "Смотри https://example.com/path сейчас"
	result, err := Process(source, feedtext.Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	if result.SearchText != source {
		t.Fatalf("обычный текст изменён: %q", result.SearchText)
	}
	if !strings.Contains(result.HTML, "https://example.com/path") {
		t.Fatalf("обычный текст потерян в HTML: %q", result.HTML)
	}
}

func TestNULRejectedInMarkdownPaths(t *testing.T) {
	cases := map[string]string{
		"в начале":   "\x00текст",
		"в середине": "тек\x00ст",
		"в конце":    "текст\x00",
		"только NUL": "\x00",
		"в ссылке":   "[x](https://example.com/\x00path)",
	}
	for name, source := range cases {
		t.Run(name, func(t *testing.T) {
			for _, kind := range []feedtext.Kind{feedtext.Post, feedtext.Comment} {
				if _, err := Process(source, kind); err == nil || markdownCode(t, err) != feederr.InvalidUTF8 {
					t.Fatalf("Process(kind=%d): ошибка = %v, ожидался invalid_utf8", kind, err)
				}
			}
			if _, err := Parse(source); err == nil || markdownCode(t, err) != feederr.InvalidUTF8 {
				t.Fatalf("Parse: ошибка = %v, ожидался invalid_utf8", err)
			}
		})
	}
}

func TestNULCannotAppearThroughMarkdownEntities(t *testing.T) {
	for _, source := range []string{
		"&#0;",
		"&#x0;",
		"&#00;",
		"а &#0; б",
		`\u0000`,
		`&#92;u0000`,
	} {
		result, err := Process(source, feedtext.Post)
		if err != nil {
			t.Fatalf("ввод %q отклонён: %v", source, err)
		}
		if strings.IndexByte(result.HTML, 0) >= 0 || strings.IndexByte(result.SearchText, 0) >= 0 {
			t.Fatalf("U+0000 попал в результат для %q: html=%q search=%q", source, result.HTML, result.SearchText)
		}
	}
}

func TestRenderedDocumentRejectsNUL(t *testing.T) {
	source := []byte("а\x00б")
	root := ast.NewDocument()
	paragraph := ast.NewParagraph()
	paragraph.AppendChild(paragraph, ast.NewTextSegment(gmtext.NewSegment(0, len(source))))
	root.AppendChild(root, paragraph)
	document := &Document{source: source, root: root}
	if _, err := document.HTML(); err == nil || markdownCode(t, err) != feederr.InvalidUTF8 {
		t.Fatalf("HTML: ошибка = %v, ожидался invalid_utf8", err)
	}
	if _, err := document.SearchText(); err == nil || markdownCode(t, err) != feederr.InvalidUTF8 {
		t.Fatalf("SearchText: ошибка = %v, ожидался invalid_utf8", err)
	}
}

func TestEmojiPreserved(t *testing.T) {
	result, err := Process("Семья 👨‍👩‍👧‍👦 и ❤️", feedtext.Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	if !strings.Contains(result.SearchText, "👨‍👩‍👧‍👦") || !strings.Contains(result.SearchText, "❤️") {
		t.Fatalf("эмодзи потеряны: %q", result.SearchText)
	}
}

func TestDeterministicAndReparse(t *testing.T) {
	source := "**x**\n\n- a\n- ++b++\n\n[link](https://example.com)"
	first, err := Process(source, feedtext.Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	second, err := Process(source, feedtext.Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	if first.HTML != second.HTML || first.SearchText != second.SearchText {
		t.Fatal("результат недетерминирован")
	}
	reparsed, err := Process(first.Source, feedtext.Post)
	if err != nil {
		t.Fatalf("повторный разбор: %v", err)
	}
	if reparsed.HTML != first.HTML || reparsed.SearchText != first.SearchText {
		t.Fatal("повторный разбор изменил результат")
	}
}

func TestDepthLimit(t *testing.T) {
	accepted := strings.Repeat("> ", MaxDepth) + "текст"
	if _, err := Process(accepted, feedtext.Post); err != nil {
		t.Fatalf("глубина %d отклонена: %v", MaxDepth, err)
	}
	rejected := strings.Repeat("> ", MaxDepth+1) + "текст"
	_, err := Process(rejected, feedtext.Post)
	if err == nil || markdownCode(t, err) != feederr.FormattingTooComplex {
		t.Fatalf("глубина %d: ошибка = %v, ожидался formatting_too_complex", MaxDepth+1, err)
	}
}

func TestNodeLimit(t *testing.T) {
	// 5 000 абзацев по одному текстовому узлу = 10 000 узлов без Document.
	accepted := strings.Repeat("a\n\n", 4_999) + "a"
	if _, err := Process(accepted, feedtext.Post); err != nil {
		t.Fatalf("10 000 узлов отклонены: %v", err)
	}
	// Замена одного текста ссылкой добавляет узел Link.
	rejected := "[x](https://example.com)" + "\n\n" + strings.Repeat("a\n\n", 4_998) + "a"
	_, err := Process(rejected, feedtext.Post)
	if err == nil || markdownCode(t, err) != feederr.FormattingTooComplex {
		t.Fatalf("10 001 узел: ошибка = %v, ожидался formatting_too_complex", err)
	}
}

func TestLinkLimit(t *testing.T) {
	link := "[x](https://example.com) "
	accepted := strings.Repeat(link, MaxLinks)
	if _, err := Process(accepted, feedtext.Post); err != nil {
		t.Fatalf("200 ссылок отклонены: %v", err)
	}
	rejected := strings.Repeat(link, MaxLinks+1)
	_, err := Process(rejected, feedtext.Post)
	if err == nil || markdownCode(t, err) != feederr.FormattingTooComplex {
		t.Fatalf("201 ссылка: ошибка = %v, ожидался formatting_too_complex", err)
	}
}

func FuzzProcess(f *testing.F) {
	seeds := []string{
		"",
		"текст",
		"**жирный** и *курсив*",
		"++подчёркнуто++",
		"[x](https://example.com)",
		"<script>alert(1)</script>",
		strings.Repeat("> ", 40) + "x",
		"👨‍👩‍👧‍👦 ❤️",
	}
	for _, seed := range seeds {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, source string) {
		if len(source) > 300_000 {
			t.Skip()
		}
		result, err := Process(source, feedtext.Comment)
		if err != nil {
			return
		}
		again, err := Process(source, feedtext.Comment)
		if err != nil || result.HTML != again.HTML || result.SearchText != again.SearchText {
			t.Fatalf("недетерминированный результат для %q", source)
		}
	})
}
