package markdown

import (
	"html"
	"net/url"
	"sort"
	"strings"
	"testing"

	feedtext "github.com/andr-235/familyspace/core/internal/feed/text"
)

// structuralAllowedTags — закрытый allowlist тегов из design §11.3.
var structuralAllowedTags = map[string]bool{
	"p": true, "br": true, "strong": true, "em": true, "u": true,
	"ul": true, "ol": true, "li": true, "blockquote": true, "a": true,
}

// structuralAllowedAttributes — закрытый allowlist атрибутов. Атрибуты
// допустимы только у ссылки.
var structuralAllowedAttributes = map[string]bool{
	"href": true, "rel": true, "target": true,
}

var structuralVoidTags = map[string]bool{"br": true}

type htmlElement struct {
	tag      string
	attrs    map[string]string
	children []*htmlElement
}

// parseHTMLStructure разбирает только собственный вывод рендерера: теги без
// raw HTML, атрибуты всегда в двойных кавычках. Этого достаточно для проверки
// закрытого allowlist без новой зависимости.
func parseHTMLStructure(t *testing.T, value string) *htmlElement {
	t.Helper()
	root := &htmlElement{tag: "#root"}
	stack := []*htmlElement{root}
	for i := 0; i < len(value); {
		if value[i] != '<' {
			next := strings.IndexByte(value[i:], '<')
			if next < 0 {
				next = len(value) - i
			}
			i += next
			continue
		}
		end := strings.IndexByte(value[i:], '>')
		if end < 0 {
			t.Fatalf("незакрытый тег в HTML: %q", value)
		}
		end += i
		raw := value[i+1 : end]
		if strings.HasPrefix(raw, "/") {
			name := strings.TrimSpace(raw[1:])
			if len(stack) == 1 {
				t.Fatalf("лишний закрывающий тег </%s>", name)
			}
			top := stack[len(stack)-1]
			if top.tag != name {
				t.Fatalf("закрывающий тег </%s> не соответствует <%s>", name, top.tag)
			}
			stack = stack[:len(stack)-1]
			i = end + 1
			continue
		}

		selfClosing := strings.HasSuffix(raw, "/")
		if selfClosing {
			raw = strings.TrimSuffix(raw, "/")
		}
		name, attrs := parseHTMLTag(t, raw)
		element := &htmlElement{tag: name, attrs: attrs}
		parent := stack[len(stack)-1]
		parent.children = append(parent.children, element)
		if !structuralVoidTags[name] && !selfClosing {
			stack = append(stack, element)
		}
		i = end + 1
	}
	if len(stack) != 1 {
		t.Fatalf("незакрытые теги в HTML: %q", value)
	}
	return root
}

func parseHTMLTag(t *testing.T, raw string) (string, map[string]string) {
	t.Helper()
	index := 0
	for index < len(raw) && raw[index] != ' ' {
		index++
	}
	name := raw[:index]
	if name == "" {
		t.Fatalf("пустое имя тега: %q", raw)
	}
	attrs := make(map[string]string)
	for index < len(raw) {
		for index < len(raw) && raw[index] == ' ' {
			index++
		}
		if index >= len(raw) {
			break
		}
		start := index
		for index < len(raw) && raw[index] != '=' && raw[index] != ' ' {
			index++
		}
		attribute := raw[start:index]
		if attribute == "" {
			t.Fatalf("пустое имя атрибута: %q", raw)
		}
		for index < len(raw) && raw[index] == ' ' {
			index++
		}
		if index >= len(raw) || raw[index] != '=' {
			t.Fatalf("атрибут %q без значения: %q", attribute, raw)
		}
		index++
		if index >= len(raw) || raw[index] != '"' {
			t.Fatalf("атрибут %q без кавычек: %q", attribute, raw)
		}
		index++
		start = index
		for index < len(raw) && raw[index] != '"' {
			index++
		}
		if index >= len(raw) {
			t.Fatalf("незакрытое значение атрибута %q: %q", attribute, raw)
		}
		if _, exists := attrs[attribute]; exists {
			t.Fatalf("повторный атрибут %q: %q", attribute, raw)
		}
		attrs[attribute] = raw[start:index]
		index++
	}
	return name, attrs
}

// assertSafeHTML проверяет структуру, закрытый allowlist тегов и атрибутов,
// точные rel/target и безопасную схему каждой ссылки.
func assertSafeHTML(t *testing.T, value string) {
	t.Helper()
	if strings.IndexByte(value, 0) >= 0 {
		t.Fatalf("U+0000 в HTML: %q", value)
	}
	root := parseHTMLStructure(t, value)
	var walk func(*htmlElement)
	walk = func(element *htmlElement) {
		if element.tag != "#root" {
			if !structuralAllowedTags[element.tag] {
				t.Fatalf("тег <%s> вне закрытого allowlist: %q", element.tag, value)
			}
			for name := range element.attrs {
				if !structuralAllowedAttributes[name] {
					t.Fatalf("атрибут %q вне закрытого allowlist: %q", name, value)
				}
				if strings.HasPrefix(strings.ToLower(name), "on") {
					t.Fatalf("обработчик события %q в HTML: %q", name, value)
				}
				if element.tag != "a" {
					t.Fatalf("атрибут %q у <%s>: %q", name, element.tag, value)
				}
			}
			if element.tag == "a" {
				if len(element.attrs) != 3 {
					t.Fatalf("у ссылки %d атрибутов, ожидалось 3: %q", len(element.attrs), value)
				}
				if got := element.attrs["rel"]; got != "nofollow noopener noreferrer ugc" {
					t.Fatalf("rel = %q, ожидалось точное значение: %q", got, value)
				}
				if got := element.attrs["target"]; got != "_blank" {
					t.Fatalf("target = %q, ожидалось _blank: %q", got, value)
				}
				href := element.attrs["href"]
				if href == "" {
					t.Fatalf("пустой href: %q", value)
				}
				decoded := html.UnescapeString(href)
				if strings.ContainsAny(decoded, "<>") {
					t.Fatalf("неэкранированный разделитель в href: %q", decoded)
				}
				parsed, err := url.Parse(decoded)
				if err != nil {
					t.Fatalf("href не разбирается: %q", decoded)
				}
				scheme := strings.ToLower(parsed.Scheme)
				if scheme != "http" && scheme != "https" {
					t.Fatalf("схема href %q недопустима: %q", scheme, decoded)
				}
				if parsed.Host == "" || parsed.Hostname() == "" {
					t.Fatalf("href без host: %q", decoded)
				}
			}
		}
		for _, child := range element.children {
			walk(child)
		}
	}
	walk(root)
}

func collectHTMLTags(t *testing.T, value string) []string {
	t.Helper()
	root := parseHTMLStructure(t, value)
	tags := make([]string, 0, 16)
	var walk func(*htmlElement)
	walk = func(element *htmlElement) {
		if element.tag != "#root" {
			tags = append(tags, element.tag)
		}
		for _, child := range element.children {
			walk(child)
		}
	}
	walk(root)
	sort.Strings(tags)
	return tags
}

// TestEscapingAndXSS проверяет точное экранирование текста и атрибутов,
// HTML-сущности, структуру результата, allowlist и безопасный повторный
// рендеринг.
func TestEscapingAndXSS(t *testing.T) {
	cases := []struct {
		name   string
		source string
		want   string
	}{
		{"ampersand", "a & b", "<p>a &amp; b</p>"},
		{"less", "a < b", "<p>a &lt; b</p>"},
		{"greater", "a > b", "<p>a &gt; b</p>"},
		{"quote", `a " b`, "<p>a &#34; b</p>"},
		{"apostrophe", "a ' b", "<p>a &#39; b</p>"},
		{"all special", `a & b < c > d " e ' f`, "<p>a &amp; b &lt; c &gt; d &#34; e &#39; f</p>"},
		{"named entities", "&amp; &lt; &gt; &quot; &apos;", "<p>&amp; &lt; &gt; &#34; &#39;</p>"},
		{"numeric entities", "&#0; &#60; &#34;", "<p>&amp;#0; &amp;#60; &amp;#34;</p>"},
		{"escaped script text", "&lt;script&gt;alert(1)&lt;/script&gt;", "<p>&lt;script&gt;alert(1)&lt;/script&gt;</p>"},
		{"entity without semicolon", "&lt script&gt;", "<p>&amp;lt script&gt;</p>"},
		{
			"attribute breakout",
			`[x](https://example.com/"onmouseover="alert(1))`,
			`<p><a href="https://example.com/&#34;onmouseover=&#34;alert(1)" rel="nofollow noopener noreferrer ugc" target="_blank">x</a></p>`,
		},
		{
			"href ampersand",
			"[x](https://example.com/?a=1&b=2)",
			`<p><a href="https://example.com/?a=1&amp;b=2" rel="nofollow noopener noreferrer ugc" target="_blank">x</a></p>`,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			result, err := Process(test.source, feedtext.Post)
			if err != nil {
				t.Fatalf("ошибка: %v", err)
			}
			if result.HTML != test.want {
				t.Fatalf("HTML = %q, ожидался %q", result.HTML, test.want)
			}
			assertSafeHTML(t, result.HTML)
			if strings.IndexByte(result.HTML, 0) >= 0 || strings.IndexByte(result.SearchText, 0) >= 0 {
				t.Fatal("U+0000 в результате")
			}

			again, err := Process(result.Source, feedtext.Post)
			if err != nil {
				t.Fatalf("повторный рендеринг: %v", err)
			}
			if again.HTML != result.HTML || again.SearchText != result.SearchText {
				t.Fatalf("повторный рендеринг изменил результат: %q → %q", result.HTML, again.HTML)
			}
			assertSafeHTML(t, again.HTML)
		})
	}
}

func TestHTMLStructureAllowlist(t *testing.T) {
	source := "**strong** *em* ++u++\n\n> quote\n\n- ul\n\n1. ol\n\nline\nbreak [link](https://example.com)"
	result, err := Process(source, feedtext.Post)
	if err != nil {
		t.Fatalf("ошибка: %v", err)
	}
	tags := collectHTMLTags(t, result.HTML)
	seen := make(map[string]bool, len(tags))
	for _, tag := range tags {
		seen[tag] = true
		if !structuralAllowedTags[tag] {
			t.Fatalf("тег %q вне allowlist", tag)
		}
	}
	for _, tag := range []string{"p", "br", "strong", "em", "u", "ul", "ol", "li", "blockquote", "a"} {
		if !seen[tag] {
			t.Fatalf("тег %q не встретился в структурной проверке", tag)
		}
	}
	assertSafeHTML(t, result.HTML)
}
