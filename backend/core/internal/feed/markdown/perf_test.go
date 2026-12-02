package markdown

import (
	"strings"
	"testing"
	"time"

	"github.com/andr-235/familyspace/core/internal/feed/feederr"
	feedtext "github.com/andr-235/familyspace/core/internal/feed/text"
)

// Вредоносные входы в пределах утверждённых лимитов. Ограничения сложности
// применяются на этапе обхода AST после разбора Goldmark: парсер всегда
// выполняется первым, поэтому длительность включает и разбор, и проверку.

func adversarialAcceptedDeep() string {
	return strings.Repeat("> ", MaxDepth) + "текст"
}

func adversarialAcceptedNodes() string {
	return strings.Repeat("a\n\n", 4_999) + "a"
}

func adversarialAcceptedLinks() string {
	return strings.Repeat("[x](https://example.com) ", MaxLinks)
}

func adversarialAcceptedFormatted() string {
	return strings.Repeat("**а** ", 3_000)
}

func adversarialDelimiters() string {
	return strings.Repeat("*a", 25_000)
}

func adversarialMaxLengthPlain() string {
	return strings.Repeat("а", 50_000)
}

func TestAdversarialInputsMeasurements(t *testing.T) {
	cases := []struct {
		name   string
		source string
		code   feederr.Code // пусто — успешная обработка
	}{
		{"глубина 32", adversarialAcceptedDeep(), ""},
		{"глубина 33", strings.Repeat("> ", MaxDepth+1) + "текст", feederr.FormattingTooComplex},
		{"10 000 узлов", adversarialAcceptedNodes(), ""},
		{"10 001 узел", "[x](https://example.com)\n\n" + strings.Repeat("a\n\n", 4_998) + "a", feederr.FormattingTooComplex},
		{"200 ссылок", adversarialAcceptedLinks(), ""},
		{"201 ссылка", adversarialAcceptedLinks() + "[x](https://example.com)", feederr.FormattingTooComplex},
		{"форматированный текст", adversarialAcceptedFormatted(), ""},
		{"50 000 кодовых точек", adversarialMaxLengthPlain(), ""},
		{"плотные разделители", adversarialDelimiters(), feederr.FormattingTooComplex},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			started := time.Now()
			result, err := Process(test.source, feedtext.Post)
			elapsed := time.Since(started)
			if test.code == "" {
				if err != nil {
					t.Fatalf("вход отклонён: %v", err)
				}
				t.Logf("принят: длительность %s, кодовых точек %d, HTML %d байт, search_text %d байт",
					elapsed, result.CodePoints, len(result.HTML), len(result.SearchText))
				return
			}
			if err == nil {
				t.Fatalf("вход принят, ожидался код %s", test.code)
			}
			if code := markdownCode(t, err); code != test.code {
				t.Fatalf("код = %s, ожидался %s", code, test.code)
			}
			t.Logf("отклонён на этапе проверки AST: длительность %s, код %s", elapsed, test.code)
		})
	}
}

func BenchmarkProcessDeepQuote(b *testing.B) {
	benchmarkProcess(b, adversarialAcceptedDeep())
}

func BenchmarkProcessMaxNodes(b *testing.B) {
	benchmarkProcess(b, adversarialAcceptedNodes())
}

func BenchmarkProcessMaxLinks(b *testing.B) {
	benchmarkProcess(b, adversarialAcceptedLinks())
}

func BenchmarkProcessFormattedText(b *testing.B) {
	benchmarkProcess(b, adversarialAcceptedFormatted())
}

func BenchmarkProcessDenseDelimiters(b *testing.B) {
	benchmarkProcess(b, adversarialDelimiters())
}

func BenchmarkProcessMaxLengthPlain(b *testing.B) {
	benchmarkProcess(b, adversarialMaxLengthPlain())
}

func benchmarkProcess(b *testing.B, source string) {
	b.Helper()
	b.ReportAllocs()
	b.SetBytes(int64(len(source)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = Process(source, feedtext.Post)
	}
}
