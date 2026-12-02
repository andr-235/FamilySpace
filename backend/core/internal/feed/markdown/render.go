package markdown

import (
	"html"
	"strings"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
	"github.com/yuin/goldmark/ast"
)

// HTML повторно проверяет сохранённый Markdown и рендерит только разрешённые
// элементы. При любой неподдерживаемой структуре возвращается ошибка, а
// частичный HTML наружу не выдаётся.
func (d *Document) HTML() (string, error) {
	var builder strings.Builder
	if err := renderNode(&builder, d.root, d.source); err != nil {
		return "", err
	}
	value := strings.TrimSuffix(builder.String(), "\n")
	if strings.IndexByte(value, 0) >= 0 {
		return "", feederr.New(feederr.InvalidUTF8)
	}
	return value, nil
}

func renderNode(builder *strings.Builder, node ast.Node, source []byte) error {
	switch value := node.(type) {
	case *ast.Document:
		return renderChildren(builder, node, source)
	case *ast.Paragraph:
		builder.WriteString("<p>")
		if err := renderChildren(builder, node, source); err != nil {
			return err
		}
		builder.WriteString("</p>\n")
	case *ast.TextBlock:
		if err := renderChildren(builder, node, source); err != nil {
			return err
		}
	case *ast.Blockquote:
		builder.WriteString("<blockquote>\n")
		if err := renderChildren(builder, node, source); err != nil {
			return err
		}
		builder.WriteString("</blockquote>\n")
	case *ast.List:
		tag := "ul"
		if value.IsOrdered() {
			tag = "ol"
		}
		builder.WriteString("<" + tag + ">\n")
		if err := renderChildren(builder, node, source); err != nil {
			return err
		}
		builder.WriteString("</" + tag + ">\n")
	case *ast.ListItem:
		builder.WriteString("<li>")
		if err := renderChildren(builder, node, source); err != nil {
			return err
		}
		builder.WriteString("</li>\n")
	case *ast.Text:
		text := html.EscapeString(string(decodeMarkdown(value.Value(source))))
		text = strings.ReplaceAll(text, "\n", "<br>")
		builder.WriteString(text)
		if value.SoftLineBreak() || value.HardLineBreak() {
			builder.WriteString("<br>")
		}
	case *ast.String:
		if value.IsCode() {
			return feederr.New(feederr.UnsupportedFormatting)
		}
		builder.WriteString(html.EscapeString(string(decodeMarkdown(value.Value))))
	case *ast.Emphasis:
		switch value.Level {
		case 1:
			builder.WriteString("<em>")
		case 2:
			builder.WriteString("<strong>")
		default:
			return feederr.New(feederr.UnsupportedFormatting)
		}
		if err := renderChildren(builder, node, source); err != nil {
			return err
		}
		if value.Level == 1 {
			builder.WriteString("</em>")
		} else {
			builder.WriteString("</strong>")
		}
	case *Underline:
		builder.WriteString("<u>")
		if err := renderChildren(builder, node, source); err != nil {
			return err
		}
		builder.WriteString("</u>")
	case *ast.Link:
		destination := string(decodeMarkdown(value.Destination))
		if !safeLink(destination) {
			return feederr.New(feederr.UnsafeLink)
		}
		writeLinkOpen(builder, destination)
		if err := renderChildren(builder, node, source); err != nil {
			return err
		}
		builder.WriteString("</a>")
	case *ast.AutoLink:
		target := string(decodeMarkdown(value.URL(source)))
		if !safeLink(target) {
			return feederr.New(feederr.UnsafeLink)
		}
		writeLinkOpen(builder, target)
		builder.WriteString(html.EscapeString(string(decodeMarkdown(value.Text(source)))))
		builder.WriteString("</a>")
	default:
		return feederr.New(feederr.UnsupportedFormatting)
	}
	return nil
}

func writeLinkOpen(builder *strings.Builder, destination string) {
	builder.WriteString(`<a href="`)
	builder.WriteString(html.EscapeString(destination))
	builder.WriteString(`" rel="nofollow noopener noreferrer ugc" target="_blank">`)
}

func renderChildren(builder *strings.Builder, node ast.Node, source []byte) error {
	for child := node.FirstChild(); child != nil; child = child.NextSibling() {
		if err := renderNode(builder, child, source); err != nil {
			return err
		}
	}
	return nil
}
