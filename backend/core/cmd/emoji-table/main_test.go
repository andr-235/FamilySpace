package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fixture — синтетический источник с теми же правилами формата, что у
// emoji-test.txt. Последовательности записаны через \u, чтобы тест не зависел
// от отображения эмодзи.
const fixture = `# emoji-test.txt
# Version: 18.0
# group: test
1F600 ; fully-qualified     # grinning face
2764 FE0F ; fully-qualified # red heart
2764 ; unqualified          # red heart without VS16
1F44D 1F3FD ; fully-qualified # thumbs up: medium skin tone
1F469 200D 1F4BB ; fully-qualified # woman technologist
1F1E6 1F1E8 ; fully-qualified # flag: Ascension Island
0031 FE0F 20E3 ; fully-qualified # keycap 1
0031 20E3 ; unqualified     # keycap 1 without VS16
1F3FB ; component           # light skin tone
`

func fixtureSHA(t *testing.T, source string) string {
	t.Helper()
	sum := sha256.Sum256([]byte(source))
	return strings.ToUpper(hex.EncodeToString(sum[:]))
}

func mustGenerate(t *testing.T, source string) *table {
	t.Helper()
	generated, err := generate([]byte(source), "18.0", fixtureSHA(t, source))
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	return generated
}

func TestGenerateBuildsExactTable(t *testing.T) {
	generated := mustGenerate(t, fixture)

	if generated.version != "18.0" {
		t.Fatalf("версия результата %q, ожидалась 18.0", generated.version)
	}
	if generated.sha256 != fixtureSHA(t, fixture) {
		t.Fatalf("SHA-256 результата %q, ожидался %q",
			generated.sha256, fixtureSHA(t, fixture))
	}

	cases := []struct {
		name      string
		input     string
		canonical string
	}{
		{"одиночный эмодзи", "\U0001F600", "\U0001F600"},
		{"сердце fully-qualified", "\u2764\uFE0F", "\u2764\uFE0F"},
		{"сердце как официальный алиас", "\u2764", "\u2764\uFE0F"},
		{"модификатор оттенка кожи", "\U0001F44D\U0001F3FD", "\U0001F44D\U0001F3FD"},
		{"ZWJ-последовательность", "\U0001F469\u200D\U0001F4BB", "\U0001F469\u200D\U0001F4BB"},
		{"флаг", "\U0001F1E6\U0001F1E8", "\U0001F1E6\U0001F1E8"},
		{"keycap fully-qualified", "\u0031\uFE0F\u20E3", "\u0031\uFE0F\u20E3"},
		{"keycap как официальный алиас", "\u0031\u20E3", "\u0031\uFE0F\u20E3"},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, ok := generated.entries[testCase.input]
			if !ok {
				t.Fatalf("ключ %s отсутствует", describeSequence(testCase.input))
			}
			if got != testCase.canonical {
				t.Fatalf("цель %s, ожидалась %s",
					describeSequence(got), describeSequence(testCase.canonical))
			}
		})
	}

	if len(generated.canonical) != 6 {
		t.Fatalf("fully-qualified записей %d, ожидалось 6", len(generated.canonical))
	}
	if len(generated.entries) != 8 {
		t.Fatalf("записей таблицы %d, ожидалось 8", len(generated.entries))
	}
	if _, ok := generated.entries["\U0001F3FB"]; ok {
		t.Fatal("компонент оттенка кожи попал в таблицу")
	}
}

func TestGroupingKeyIsNotAKey(t *testing.T) {
	source := `# Version: 18.0
1F600 FE0F ; fully-qualified # grinning face with VS16
`
	generated, err := generate([]byte(source), "18.0", fixtureSHA(t, source))
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if _, ok := generated.entries["\U0001F600\uFE0F"]; !ok {
		t.Fatal("официальная форма отсутствует")
	}
	if _, ok := generated.entries["\U0001F600"]; ok {
		t.Fatal("форма без селекторов стала допустимым ключом")
	}
}

func TestBuildTableRejectsNoFullyQualified(t *testing.T) {
	groups := []group{{
		key:     "\u2764",
		entries: []entry{{line: 1, sequence: "\u2764", status: statusUnqualified}},
	}}
	if _, err := buildTable(groups); err == nil {
		t.Fatal("группа без fully-qualified принята")
	}
}

func TestBuildTableRejectsMultipleFullyQualified(t *testing.T) {
	groups := []group{{
		key: "\u2764",
		entries: []entry{
			{line: 1, sequence: "\u2764\uFE0F", status: statusFullyQualified},
			{line: 2, sequence: "\u2764\uFE0E", status: statusFullyQualified},
		},
	}}
	if _, err := buildTable(groups); err == nil {
		t.Fatal("группа с двумя fully-qualified записями принята")
	}
}

func TestBuildTableRejectsConflictingKeys(t *testing.T) {
	groups := []group{
		{
			key: "\u2764",
			entries: []entry{
				{line: 1, sequence: "\u2764\uFE0F", status: statusFullyQualified},
				{line: 2, sequence: "\u2764", status: statusUnqualified},
			},
		},
		{
			key:     "\u2764\uFE0F",
			entries: []entry{{line: 3, sequence: "\u2764", status: statusFullyQualified}},
		},
	}
	if _, err := buildTable(groups); err == nil {
		t.Fatal("конфликт ключей не обнаружен")
	}
}

func TestBuildTableRejectsDuplicateCanonical(t *testing.T) {
	groups := []group{
		{
			key:     "\U0001F600",
			entries: []entry{{line: 1, sequence: "\U0001F600", status: statusFullyQualified}},
		},
		{
			key:     "\U0001F600\uFE0F",
			entries: []entry{{line: 2, sequence: "\U0001F600", status: statusFullyQualified}},
		},
	}
	if _, err := buildTable(groups); err == nil {
		t.Fatal("повтор канонической формы между группами не обнаружен")
	}
}

func TestBuildTableRejectsUnstableNFC(t *testing.T) {
	groups := []group{{
		key:     "e\u0301",
		entries: []entry{{line: 1, sequence: "e\u0301", status: statusFullyQualified}},
	}}
	if _, err := buildTable(groups); err == nil {
		t.Fatal("нестабильная NFC-форма принята")
	}
}

func TestBuildTableRejectsTooLongSequence(t *testing.T) {
	for name, sequence := range map[string]string{
		"больше 64 байт":          strings.Repeat("A", 65),
		"больше 10 кодовых точек": strings.Repeat("\U0001F600", 11),
	} {
		t.Run(name, func(t *testing.T) {
			groups := []group{{
				key:     sequence,
				entries: []entry{{line: 1, sequence: sequence, status: statusFullyQualified}},
			}}
			if _, err := buildTable(groups); err == nil {
				t.Fatalf("последовательность длиной %d байт / %d кодовых точек принята",
					len(sequence), len([]rune(sequence)))
			}
		})
	}
}

func TestParseSourceRejectsCorruptedInput(t *testing.T) {
	cases := map[string]string{
		"нет разделителя":      "1F600 fully-qualified # grinning face",
		"неизвестный статус":   "1F600 ; qualified # grinning face",
		"некорректная точка":   "ZZZZ ; fully-qualified # broken",
		"пустая строка данных": "; fully-qualified # broken",
		"суррогат":             "D800 ; fully-qualified # broken",
	}
	for name, source := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := parseSource(strings.NewReader(source)); err == nil {
				t.Fatal("повреждённый формат принят")
			}
		})
	}
}

func TestVerifySourceRejectsWrongChecksum(t *testing.T) {
	if _, _, err := verifySource([]byte(fixture), "18.0", strings.Repeat("0", 64)); err == nil {
		t.Fatal("неверная контрольная сумма принята")
	}
}

func TestVerifySourceRejectsWrongVersion(t *testing.T) {
	if _, _, err := verifySource([]byte(fixture), "17.0", fixtureSHA(t, fixture)); err == nil {
		t.Fatal("неверная версия принята")
	}
}

func TestVerifySourceRejectsMissingVersion(t *testing.T) {
	source := "1F600 ; fully-qualified # grinning face\n"
	if _, _, err := verifySource([]byte(source), "18.0", fixtureSHA(t, source)); err == nil {
		t.Fatal("источник без версии принят")
	}
}

func TestRenderIsDeterministic(t *testing.T) {
	first, err := render(mustGenerate(t, fixture), "table.txt")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	second, err := render(mustGenerate(t, fixture), "table.txt")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if string(first) != string(second) {
		t.Fatal("повторная генерация дала другой Go-файл")
	}
	if !strings.Contains(string(first), "DO NOT EDIT") {
		t.Fatal("в сгенерированном файле нет предупреждения о ручном редактировании")
	}

	dataFirst := renderData(mustGenerate(t, fixture))
	dataSecond := renderData(mustGenerate(t, fixture))
	if string(dataFirst) != string(dataSecond) {
		t.Fatal("повторная генерация дала другой файл данных")
	}
	if !strings.Contains(string(dataFirst), "DO NOT EDIT") {
		t.Fatal("в файле данных нет предупреждения о ручном редактировании")
	}
}

// TestRenderDataEncodesEntries доказывает, что файл данных хранит канонические
// ключи без повтора значения, а официальные алиасы — с явной целью.
func TestRenderDataEncodesEntries(t *testing.T) {
	rendered := string(renderData(mustGenerate(t, fixture)))
	for _, want := range []string{
		"\n1F600\n",
		"\n2764=2764 FE0F\n",
		"\n31 20E3=31 FE0F 20E3\n",
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("в файле данных нет строки %q", want)
		}
	}
	if strings.Contains(rendered, "1F3FB") {
		t.Fatal("компонент оттенка кожи попал в файл данных")
	}
}

// TestRenderUsesVerifiedMetadata доказывает, что шапка и константы файла
// берутся из проверенного источника, а не из глобальных констант генератора.
func TestRenderUsesVerifiedMetadata(t *testing.T) {
	source := strings.Replace(fixture, "# Version: 18.0", "# Version: 19.0", 1)
	sum := fixtureSHA(t, source)
	generated, err := generate([]byte(source), "19.0", sum)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	rendered, err := render(generated, "table.txt")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	for _, want := range []string{
		"// Source: emoji-test.txt (Unicode 19.0)",
		"// Source SHA-256: " + sum,
		`const SourceVersion = "19.0"`,
		`const SourceSHA256 = "` + sum + `"`,
		"//go:embed table.txt",
	} {
		if !strings.Contains(string(rendered), want) {
			t.Fatalf("в сгенерированном файле нет %q", want)
		}
	}
	if strings.Contains(string(rendered), "Unicode 18.0") {
		t.Fatal("в сгенерированном файле остались метаданные другой версии")
	}
}

// TestCommittedTableIsUpToDate доказывает, что закоммиченные файлы получены
// из зафиксированного источника этим генератором без ручных правок.
func TestCommittedTableIsUpToDate(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "internal", "feed", "emoji", "testdata", "emoji-test.txt"))
	if err != nil {
		t.Fatalf("источник не прочитан: %v", err)
	}
	generated, err := generate(data, sourceVersion, sourceSHA256)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}

	committedCode, err := os.ReadFile(filepath.Join("..", "..", "internal", "feed", "emoji", "table.go"))
	if err != nil {
		t.Fatalf("таблица не прочитана: %v", err)
	}
	renderedCode, err := render(generated, "table.txt")
	if err != nil {
		t.Fatalf("render: %v", err)
	}
	if string(renderedCode) != string(committedCode) {
		t.Fatal("table.go не совпадает с результатом генератора; выполните go generate ./internal/feed/emoji")
	}

	committedData, err := os.ReadFile(filepath.Join("..", "..", "internal", "feed", "emoji", "table.txt"))
	if err != nil {
		t.Fatalf("файл данных не прочитан: %v", err)
	}
	if string(renderData(generated)) != string(committedData) {
		t.Fatal("table.txt не совпадает с результатом генератора; выполните go generate ./internal/feed/emoji")
	}
}

func TestRealSourceStatistics(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "internal", "feed", "emoji", "testdata", "emoji-test.txt"))
	if err != nil {
		t.Fatalf("источник не прочитан: %v", err)
	}
	generated, err := generate(data, sourceVersion, sourceSHA256)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	if len(generated.canonical) != 3963 {
		t.Fatalf("fully-qualified записей %d, ожидалось 3963", len(generated.canonical))
	}
	if generated.maxBytes != 35 {
		t.Fatalf("максимальная длина %d байт, ожидалось 35", generated.maxBytes)
	}
	if generated.maxCodePoints != 10 {
		t.Fatalf("максимум кодовых точек %d, ожидалось 10", generated.maxCodePoints)
	}
}
