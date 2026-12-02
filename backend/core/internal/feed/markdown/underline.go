package markdown

import (
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	gparser "github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// KindUnderline — узел подчёркивания, единственного собственного расширения
// Markdown в Family Feed.
var KindUnderline = ast.NewNodeKind("Underline")

// Underline — inline-узел ++подчёркнутого текста++.
type Underline struct {
	ast.BaseInline
}

// Kind реализует ast.Node.
func (n *Underline) Kind() ast.NodeKind {
	return KindUnderline
}

// Dump реализует ast.Node для отладки.
func (n *Underline) Dump(source []byte, level int) {
	ast.DumpHelper(n, source, level, nil, nil)
}

type underlineDelimiterProcessor struct{}

func (p *underlineDelimiterProcessor) IsDelimiter(b byte) bool {
	return b == '+'
}

func (p *underlineDelimiterProcessor) CanOpenCloser(opener, closer *gparser.Delimiter) bool {
	return opener.Char == '+' && closer.Char == '+' && opener.Length == 2 && closer.Length == 2
}

func (p *underlineDelimiterProcessor) OnMatch(int) ast.Node {
	return &Underline{}
}

var defaultUnderlineProcessor = &underlineDelimiterProcessor{}

type underlineParser struct{}

func (p *underlineParser) Trigger() []byte {
	return []byte{'+'}
}

func (p *underlineParser) Parse(parent ast.Node, block text.Reader, pc gparser.Context) ast.Node {
	line, segment := block.PeekLine()
	before := block.PrecendingCharacter()
	if before == '+' {
		return nil
	}
	if len(line) < 2 || line[0] != '+' || line[1] != '+' {
		return nil
	}
	// Последовательности из трёх и более плюсов остаются обычным текстом:
	// это делает семантику граничных случаев предсказуемой.
	if len(line) > 2 && line[2] == '+' {
		return nil
	}

	node := gparser.ScanDelimiter(line, before, 2, defaultUnderlineProcessor)
	if node == nil || node.Length != 2 {
		return nil
	}
	node.Segment = segment.WithStop(segment.Start + node.OriginalLength)
	block.Advance(node.OriginalLength)
	pc.PushDelimiter(node)
	return node
}

type underlineExtension struct{}

func (e *underlineExtension) Extend(m goldmark.Markdown) {
	m.Parser().AddOptions(gparser.WithInlineParsers(
		util.Prioritized(&underlineParser{}, 450),
	))
}
