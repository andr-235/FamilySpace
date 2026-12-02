package markdown

import (
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
	"github.com/yuin/goldmark/ast"
)

// SearchText извлекает обычный текст из проверенного AST. Адреса ссылок,
// адреса autolink, служебные символы Markdown и HTML в проекцию не попадают.
// Подпись обычной Markdown-ссылки остаётся текстом.
func (d *Document) SearchText() (string, error) {
	value, err := searchNode(d.root, d.source)
	if err != nil {
		return "", err
	}
	if strings.IndexByte(value, 0) >= 0 {
		return "", feederr.New(feederr.InvalidUTF8)
	}
	return normalizeSearch(value), nil
}

func searchNode(node ast.Node, source []byte) (string, error) {
	switch value := node.(type) {
	case *ast.Document:
		return searchBlocks(node, source)
	case *ast.Paragraph, *ast.TextBlock:
		return searchInline(node, source)
	case *ast.Blockquote:
		return searchBlocks(node, source)
	case *ast.List:
		items := make([]string, 0, node.ChildCount())
		for child := node.FirstChild(); child != nil; child = child.NextSibling() {
			text, err := searchNode(child, source)
			if err != nil {
				return "", err
			}
			items = append(items, text)
		}
		return strings.Join(items, "\n"), nil
	case *ast.ListItem:
		blocks := make([]string, 0, node.ChildCount())
		for child := node.FirstChild(); child != nil; child = child.NextSibling() {
			text, err := searchNode(child, source)
			if err != nil {
				return "", err
			}
			blocks = append(blocks, text)
		}
		return strings.Join(blocks, "\n"), nil
	case *ast.Text:
		text := string(decodeMarkdown(value.Value(source)))
		if value.SoftLineBreak() || value.HardLineBreak() {
			text += "\n"
		}
		return text, nil
	case *ast.String:
		if value.IsCode() {
			return "", feederr.New(feederr.UnsupportedFormatting)
		}
		return string(decodeMarkdown(value.Value)), nil
	case *ast.Emphasis, *Underline, *ast.Link:
		return searchInline(node, source)
	case *ast.AutoLink:
		// Адрес автоматической ссылки в поисковую проекцию не попадает:
		// отображаемый текст autolink совпадает с адресом. Разделение
		// соседних текстовых узлов обеспечивает searchInline.
		return "", nil
	default:
		return "", feederr.New(feederr.UnsupportedFormatting)
	}
}

func searchBlocks(node ast.Node, source []byte) (string, error) {
	blocks := make([]string, 0, node.ChildCount())
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		text, err := searchNode(child, source)
		if err != nil {
			return "", err
		}
		blocks = append(blocks, strings.TrimSpace(text))
	}
	return strings.Join(blocks, "\n\n"), nil
}

func searchInline(node ast.Node, source []byte) (string, error) {
	var builder strings.Builder
	hasContent := false
	lastSpace := true
	// Исключённый autolink не должен склеивать соседние слова в поисковой
	// проекции: между ними ставится один пробел, если граница ещё не
	// разделена пробельным символом.
	pendingSeparator := false
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		text, err := searchNode(child, source)
		if err != nil {
			return "", err
		}
		if text == "" {
			// Узел не дал текста (например, исключённый autolink или
			// разметка вокруг него). Граница слов должна сохраниться.
			pendingSeparator = hasContent
			continue
		}
		if pendingSeparator {
			first, _ := utf8.DecodeRuneInString(text)
			if !lastSpace && !unicode.IsSpace(first) {
				builder.WriteByte(' ')
			}
			pendingSeparator = false
		}
		builder.WriteString(text)
		hasContent = true
		last, _ := utf8.DecodeLastRuneInString(text)
		lastSpace = unicode.IsSpace(last)
	}
	return builder.String(), nil
}

func normalizeSearch(value string) string {
	value = strings.TrimSpace(value)
	for strings.Contains(value, "\n\n\n") {
		value = strings.ReplaceAll(value, "\n\n\n", "\n\n")
	}
	return value
}
