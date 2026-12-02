// Package markdown реализует единый конвейер Family Feed: разбор Goldmark,
// закрытый allowlist AST, безопасный HTML и текстовую проекцию search_text.
package markdown

import (
	"net/url"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
	feedtext "github.com/andr-235/familyspace/core/internal/feed/text"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	gparser "github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

const (
	// MaxDepth — максимальная вложенность контейнерных узлов без Document.
	MaxDepth = 32
	// MaxNodes — максимальное число узлов без корневого Document.
	MaxNodes = 10_000
	// MaxLinks — максимальное число ссылок и autolink-узлов.
	MaxLinks = 200
)

var parserPool = sync.Pool{
	New: func() any {
		return goldmark.New(goldmark.WithExtensions(&underlineExtension{})).Parser()
	},
}

// Document — проверенный AST и нормализованный исходный текст.
type Document struct {
	source []byte
	root   ast.Node
	links  int
}

// Result — единый результат обработки текста публикации.
type Result struct {
	Source     string
	HTML       string
	SearchText string
	CodePoints int
}

// Process нормализует и проверяет текст, строит AST, безопасный HTML и
// search_text из одного разбора.
func Process(source string, kind feedtext.Kind) (*Result, error) {
	normalized, count, err := feedtext.Validate(source, kind)
	if err != nil {
		return nil, err
	}
	document, err := Parse(normalized)
	if err != nil {
		return nil, err
	}
	html, err := document.HTML()
	if err != nil {
		return nil, err
	}
	searchText, err := document.SearchText()
	if err != nil {
		return nil, err
	}
	return &Result{
		Source:     normalized,
		HTML:       html,
		SearchText: searchText,
		CodePoints: count,
	}, nil
}

// Parse разбирает уже нормализованный или исходный текст и проверяет AST.
// Parse отклоняет некорректный UTF-8 и U+0000, но не проверяет продуктовый
// лимит кодовых точек: вызывающий код обязан выполнить проверку длины до
// вызова Parse, иначе парсер обработает вход сверх лимита. Process выполняет
// эту проверку первым шагом.
func Parse(source string) (*Document, error) {
	normalized, err := feedtext.Normalize(source)
	if err != nil {
		return nil, err
	}
	bytes := []byte(normalized)
	parser := parserPool.Get().(gparser.Parser)
	defer parserPool.Put(parser)

	root := parser.Parse(text.NewReader(bytes))
	links, err := validateTree(root, bytes)
	if err != nil {
		return nil, err
	}
	return &Document{source: bytes, root: root, links: links}, nil
}

func isContainer(node ast.Node) bool {
	switch node.(type) {
	case *ast.Blockquote, *ast.List, *ast.ListItem, *ast.Emphasis, *Underline, *ast.Link, *ast.AutoLink:
		return true
	default:
		return false
	}
}

func unsupported() error {
	return feederr.New(feederr.UnsupportedFormatting)
}

func validateNode(node ast.Node, source []byte) error {
	switch value := node.(type) {
	case *ast.Document,
		*ast.Paragraph,
		*ast.TextBlock,
		*ast.Blockquote,
		*ast.List,
		*ast.ListItem,
		*Underline:
		// Разрешённые структурные узлы.
	case *ast.Text:
		// Обычный текст и эмодзи.
	case *ast.String:
		if value.IsCode() {
			return unsupported()
		}
	case *ast.Emphasis:
		if value.Level != 1 && value.Level != 2 {
			return unsupported()
		}
	case *ast.Link:
		if len(value.Destination) == 0 || !safeLink(string(decodeMarkdown(value.Destination))) {
			return feederr.New(feederr.UnsafeLink)
		}
	case *ast.AutoLink:
		if !safeLink(string(decodeMarkdown(value.URL(source)))) {
			return feederr.New(feederr.UnsafeLink)
		}
	default:
		return unsupported()
	}
	if len(node.Attributes()) > 0 {
		return unsupported()
	}
	return nil
}

// decodeMarkdown раскрывает HTML-сущности и обратные слеши, как это делает
// стандартный writer Goldmark, до проверки и экранирования.
func decodeMarkdown(value []byte) []byte {
	return util.UnescapePunctuations(util.ResolveEntityNames(value))
}

func safeLink(raw string) bool {
	if raw == "" || !utf8.ValidString(raw) {
		return false
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return false
		}
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return false
	}
	return parsed.Host != "" && parsed.Hostname() != ""
}

// validateTree проверяет allowlist, глубину, число узлов и ссылок.
func validateTree(root ast.Node, source []byte) (int, error) {
	nodes := 0
	links := 0
	var walk func(ast.Node, int) error
	walk = func(node ast.Node, depth int) error {
		if node.Kind() != ast.KindDocument {
			nodes++
			if nodes > MaxNodes {
				return feederr.New(feederr.FormattingTooComplex)
			}
		}
		if err := validateNode(node, source); err != nil {
			return err
		}
		childDepth := depth
		if isContainer(node) {
			childDepth++
			if childDepth > MaxDepth {
				return feederr.New(feederr.FormattingTooComplex)
			}
		}
		switch node.(type) {
		case *ast.Link, *ast.AutoLink:
			links++
			if links > MaxLinks {
				return feederr.New(feederr.FormattingTooComplex)
			}
		}
		for child := node.FirstChild(); child != nil; child = child.NextSibling() {
			if err := walk(child, childDepth); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(root, 0); err != nil {
		return 0, err
	}
	return links, nil
}
