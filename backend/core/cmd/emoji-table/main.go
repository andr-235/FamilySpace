// Command emoji-table генерирует таблицу допустимых Unicode-реакций Family Feed
// из зафиксированного файла emoji-test.txt.
//
// Команда не ходит в сеть: исходный файл лежит в репозитории, его версия и
// SHA-256 проверяются перед разбором. Повторная генерация даёт побайтово те же
// файлы: Go-файл с метаданными и компактный файл данных для //go:embed.
// Сгенерированные файлы нельзя редактировать вручную.
//
// Запуск из каталога backend/core:
//
//	go run ./cmd/emoji-table
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"go/format"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	sourceVersion         = "18.0"
	sourceSHA256          = "8F3735CDA1F92A779D78AF67CF86066BB1F07143DC22F2AC29394D9BC57AB21A"
	maxSequenceBytes      = 64
	maxSequenceCodePoints = 10

	statusFullyQualified     = "fully-qualified"
	statusMinimallyQualified = "minimally-qualified"
	statusUnqualified        = "unqualified"
	statusComponent          = "component"
)

// entry — одна официальная строка emoji-test.txt.
type entry struct {
	line     int
	sequence string
	status   string
}

// group объединяет официальные записи одного эмодзи, различающиеся только
// селекторами вариации. Ключ группы используется только при генерации и
// никогда не становится допустимым ключом таблицы.
type group struct {
	key     string
	entries []entry
}

// table — результат генерации вместе с проверенными метаданными источника.
type table struct {
	version       string
	sha256        string
	entries       map[string]string
	canonical     []string
	maxBytes      int
	maxCodePoints int
}

func main() {
	source := flag.String("source", filepath.Join("internal", "feed", "emoji", "testdata", "emoji-test.txt"),
		"путь к зафиксированному emoji-test.txt")
	output := flag.String("output", filepath.Join("internal", "feed", "emoji", "table.go"),
		"путь к сгенерированному Go-файлу с метаданными")
	dataOutput := flag.String("data", filepath.Join("internal", "feed", "emoji", "table.txt"),
		"путь к сгенерированному файлу данных")
	flag.Parse()

	if filepath.Dir(*output) != filepath.Dir(*dataOutput) {
		fmt.Fprintln(os.Stderr, "emoji-table: Go-файл и файл данных должны лежать в одном каталоге")
		os.Exit(1)
	}

	data, err := os.ReadFile(*source)
	if err != nil {
		fmt.Fprintln(os.Stderr, "emoji-table: исходный файл не прочитан:", err)
		os.Exit(1)
	}
	generated, err := generate(data, sourceVersion, sourceSHA256)
	if err != nil {
		fmt.Fprintln(os.Stderr, "emoji-table:", err)
		os.Exit(1)
	}
	rendered, err := render(generated, filepath.Base(*dataOutput))
	if err != nil {
		fmt.Fprintln(os.Stderr, "emoji-table:", err)
		os.Exit(1)
	}
	renderedData := renderData(generated)
	if err := writeFileAtomically(*dataOutput, renderedData); err != nil {
		fmt.Fprintln(os.Stderr, "emoji-table: данные не записаны:", err)
		os.Exit(1)
	}
	if err := writeFileAtomically(*output, rendered); err != nil {
		fmt.Fprintln(os.Stderr, "emoji-table: Go-файл не записан:", err)
		os.Exit(1)
	}
	fmt.Printf("emoji-table: Unicode %s, записей %d, fully-qualified %d, максимум %d байт / %d кодовых точек, файлы %s, %s\n",
		generated.version, len(generated.entries), len(generated.canonical),
		generated.maxBytes, generated.maxCodePoints, *output, *dataOutput)
}

// generate проверяет источник, разбирает его и строит таблицу.
func generate(data []byte, wantVersion, wantSHA string) (*table, error) {
	version, sum, err := verifySource(data, wantVersion, wantSHA)
	if err != nil {
		return nil, err
	}
	entries, err := parseSource(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	result, err := buildTable(groupEntries(entries))
	if err != nil {
		return nil, err
	}
	result.version = version
	result.sha256 = sum
	return result, nil
}

// verifySource проверяет контрольную сумму и версию зафиксированного файла и
// возвращает фактические значения, а не ожидаемые.
func verifySource(data []byte, wantVersion, wantSHA string) (string, string, error) {
	sum := sha256.Sum256(data)
	got := strings.ToUpper(hex.EncodeToString(sum[:]))
	if !strings.EqualFold(got, strings.TrimSpace(wantSHA)) {
		return "", "", fmt.Errorf("SHA-256 источника %s, ожидался %s", got, strings.ToUpper(strings.TrimSpace(wantSHA)))
	}
	version, err := declaredVersion(data)
	if err != nil {
		return "", "", err
	}
	if version != wantVersion {
		return "", "", fmt.Errorf("версия источника %q, ожидалась %q", version, wantVersion)
	}
	return version, got, nil
}

// declaredVersion читает строку "# Version:" из заголовка файла.
func declaredVersion(data []byte) (string, error) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "# Version:") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# Version:")), nil
		}
	}
	if err := scanner.Err(); err != nil {
		return "", fmt.Errorf("заголовок источника не прочитан: %w", err)
	}
	return "", errors.New("в источнике нет строки \"# Version:\"")
}

// parseSource разбирает официальные строки файла. Любая непустая строка вне
// комментариев обязана иметь корректный формат: повреждённый файл — ошибка, а не
// молчаливый пропуск.
func parseSource(r io.Reader) ([]entry, error) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)

	var entries []entry
	lineNumber := 0
	for scanner.Scan() {
		lineNumber++
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		semicolon := strings.IndexByte(line, ';')
		if semicolon < 0 {
			return nil, fmt.Errorf("строка %d: отсутствует разделитель \";\"", lineNumber)
		}
		hexPart := strings.TrimSpace(line[:semicolon])
		statusPart := strings.TrimSpace(line[semicolon+1:])
		if hash := strings.IndexByte(statusPart, '#'); hash >= 0 {
			statusPart = strings.TrimSpace(statusPart[:hash])
		}
		switch statusPart {
		case statusFullyQualified, statusMinimallyQualified, statusUnqualified, statusComponent:
		default:
			return nil, fmt.Errorf("строка %d: неизвестный статус %q", lineNumber, statusPart)
		}
		if hexPart == "" {
			return nil, fmt.Errorf("строка %d: пустая последовательность", lineNumber)
		}
		sequence, err := decodeSequence(hexPart)
		if err != nil {
			return nil, fmt.Errorf("строка %d: %w", lineNumber, err)
		}
		entries = append(entries, entry{line: lineNumber, sequence: sequence, status: statusPart})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("источник не прочитан: %w", err)
	}
	if len(entries) == 0 {
		return nil, errors.New("в источнике нет официальных записей")
	}
	return entries, nil
}

// decodeSequence собирает строку из шестнадцатеричных кодовых точек.
func decodeSequence(hexPart string) (string, error) {
	var builder strings.Builder
	for _, field := range strings.Fields(hexPart) {
		value, err := strconv.ParseUint(field, 16, 32)
		if err != nil {
			return "", fmt.Errorf("некорректная кодовая точка %q", field)
		}
		r := rune(value)
		if !utf8.ValidRune(r) {
			return "", fmt.Errorf("недопустимая кодовая точка %q", field)
		}
		builder.WriteRune(r)
	}
	return builder.String(), nil
}

// groupEntries группирует записи по официальному составу файла: строки одного
// эмодзи различаются только селекторами вариации FE0F/FE0E. Компоненты в
// таблицу не входят.
func groupEntries(entries []entry) []group {
	index := make(map[string]int)
	var groups []group
	for _, item := range entries {
		if item.status == statusComponent {
			continue
		}
		key := stripVariationSelectors(item.sequence)
		position, ok := index[key]
		if !ok {
			position = len(groups)
			index[key] = position
			groups = append(groups, group{key: key})
		}
		groups[position].entries = append(groups[position].entries, item)
	}
	sort.Slice(groups, func(i, j int) bool { return groups[i].key < groups[j].key })
	return groups
}

// stripVariationSelectors удаляет только селекторы вариации. Результат служит
// ключом группировки и не попадает в таблицу как допустимое значение ввода.
func stripVariationSelectors(sequence string) string {
	var builder strings.Builder
	for _, r := range sequence {
		if r == '\uFE0F' || r == '\uFE0E' {
			continue
		}
		builder.WriteRune(r)
	}
	return builder.String()
}

// buildTable проверяет инварианты и строит точное отображение «официальная
// форма → каноническая fully-qualified форма».
func buildTable(groups []group) (*table, error) {
	result := &table{entries: make(map[string]string)}
	canonical := make(map[string]struct{})

	for _, current := range groups {
		var canonicalEntry *entry
		for i := range current.entries {
			if current.entries[i].status != statusFullyQualified {
				continue
			}
			if canonicalEntry != nil {
				return nil, fmt.Errorf("группа %s: несколько fully-qualified записей",
					describeSequence(current.key))
			}
			canonicalEntry = &current.entries[i]
		}
		if canonicalEntry == nil {
			return nil, fmt.Errorf("группа %s: нет fully-qualified записи",
				describeSequence(current.key))
		}
		if _, exists := canonical[canonicalEntry.sequence]; exists {
			return nil, fmt.Errorf("последовательность %s: каноническая форма повторяется в разных группах",
				describeSequence(canonicalEntry.sequence))
		}
		canonical[canonicalEntry.sequence] = struct{}{}

		for _, item := range current.entries {
			if err := validateSequence(item.sequence); err != nil {
				return nil, fmt.Errorf("строка %d: %w", item.line, err)
			}
			if existing, ok := result.entries[item.sequence]; ok {
				if existing != canonicalEntry.sequence {
					return nil, fmt.Errorf("конфликт ключа %s: цели %s и %s",
						describeSequence(item.sequence),
						describeSequence(existing),
						describeSequence(canonicalEntry.sequence))
				}
				continue
			}
			result.entries[item.sequence] = canonicalEntry.sequence
			if size := len(item.sequence); size > result.maxBytes {
				result.maxBytes = size
			}
			if count := utf8.RuneCountInString(item.sequence); count > result.maxCodePoints {
				result.maxCodePoints = count
			}
		}
	}

	for sequence := range canonical {
		if _, ok := result.entries[sequence]; !ok {
			return nil, fmt.Errorf("каноническая форма %s отсутствует среди ключей",
				describeSequence(sequence))
		}
	}
	result.canonical = make([]string, 0, len(canonical))
	for sequence := range canonical {
		result.canonical = append(result.canonical, sequence)
	}
	sort.Strings(result.canonical)
	return result, nil
}

// validateSequence проверяет длину, UTF-8 и NFC-стабильность официальной формы.
func validateSequence(sequence string) error {
	if sequence == "" {
		return errors.New("пустая последовательность")
	}
	if !utf8.ValidString(sequence) {
		return fmt.Errorf("последовательность %s: некорректный UTF-8", describeSequence(sequence))
	}
	if size := len(sequence); size > maxSequenceBytes {
		return fmt.Errorf("последовательность %s: %d байт, предел %d",
			describeSequence(sequence), size, maxSequenceBytes)
	}
	if count := utf8.RuneCountInString(sequence); count > maxSequenceCodePoints {
		return fmt.Errorf("последовательность %s: %d кодовых точек, предел %d",
			describeSequence(sequence), count, maxSequenceCodePoints)
	}
	if normalized := norm.NFC.String(sequence); normalized != sequence {
		return fmt.Errorf("последовательность %s: нестабильная NFC-форма", describeSequence(sequence))
	}
	return nil
}

// render формирует детерминированный Go-файл: метаданные источника, ссылку на
// встроенный файл данных и константы. Сами записи пишет renderData.
func render(generated *table, dataName string) ([]byte, error) {
	var builder strings.Builder
	builder.WriteString("// Code generated by cmd/emoji-table from testdata/emoji-test.txt; DO NOT EDIT.\n")
	builder.WriteString("//\n")
	fmt.Fprintf(&builder, "// Source: emoji-test.txt (Unicode %s)\n", generated.version)
	fmt.Fprintf(&builder, "// Source SHA-256: %s\n", generated.sha256)
	fmt.Fprintf(&builder, "// Fully-qualified sequences: %d\n", len(generated.canonical))
	fmt.Fprintf(&builder, "// Table entries (official forms and aliases): %d\n", len(generated.entries))
	fmt.Fprintf(&builder, "// Longest official sequence: %d bytes, %d code points; storage limit: %d bytes, %d code points.\n",
		generated.maxBytes, generated.maxCodePoints, maxSequenceBytes, maxSequenceCodePoints)
	builder.WriteString("// Unicode data license: see testdata/LICENSE-UNICODE.txt.\n")
	builder.WriteString("// Regenerate: go generate ./internal/feed/emoji (from backend/core).\n\n")
	builder.WriteString("package emoji\n\n")
	builder.WriteString("import _ \"embed\"\n\n")
	builder.WriteString("// SourceVersion — версия Unicode, из которой построена таблица.\n")
	fmt.Fprintf(&builder, "const SourceVersion = %q\n\n", generated.version)
	builder.WriteString("// SourceSHA256 — контрольная сумма зафиксированного emoji-test.txt.\n")
	fmt.Fprintf(&builder, "const SourceSHA256 = %q\n\n", generated.sha256)
	builder.WriteString("// CanonicalCount — число fully-qualified последовательностей.\n")
	fmt.Fprintf(&builder, "const CanonicalCount = %d\n\n", len(generated.canonical))
	builder.WriteString("// EntryCount — число строк таблицы, включая официальные алиасы.\n")
	fmt.Fprintf(&builder, "const EntryCount = %d\n\n", len(generated.entries))
	builder.WriteString("// MaxSequenceBytes — верхняя граница хранения последовательности.\n")
	fmt.Fprintf(&builder, "const MaxSequenceBytes = %d\n\n", maxSequenceBytes)
	builder.WriteString("// MaxSequenceCodePoints — верхняя граница числа кодовых точек.\n")
	fmt.Fprintf(&builder, "const MaxSequenceCodePoints = %d\n\n", maxSequenceCodePoints)
	builder.WriteString("// tableData — сжатое представление таблицы, разбираемое при инициализации.\n")
	fmt.Fprintf(&builder, "//go:embed %s\n", dataName)
	builder.WriteString("var tableData string\n")

	formatted, err := format.Source([]byte(builder.String()))
	if err != nil {
		return nil, fmt.Errorf("сгенерированный файл не форматируется: %w", err)
	}
	return formatted, nil
}

// renderData формирует компактный файл данных: одна строка на запись,
// шестнадцатеричные кодовые точки через пробел. Знак "=" отделяет каноническую
// форму и присутствует только у официальных алиасов.
func renderData(generated *table) []byte {
	keys := make([]string, 0, len(generated.entries))
	for key := range generated.entries {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	var builder strings.Builder
	builder.WriteString("# Code generated by cmd/emoji-table from testdata/emoji-test.txt; DO NOT EDIT.\n")
	fmt.Fprintf(&builder, "# Unicode %s, SHA-256 %s\n", generated.version, generated.sha256)
	fmt.Fprintf(&builder, "# %d entries, %d fully-qualified; key=canonical, \"=\" omitted for canonical keys.\n",
		len(generated.entries), len(generated.canonical))
	for _, key := range keys {
		builder.WriteString(encodeSequence(key))
		if canonical := generated.entries[key]; canonical != key {
			builder.WriteByte('=')
			builder.WriteString(encodeSequence(canonical))
		}
		builder.WriteByte('\n')
	}
	return []byte(builder.String())
}

// encodeSequence записывает последовательность шестнадцатеричными кодовыми
// точками, чтобы файл данных не содержал невидимых символов.
func encodeSequence(sequence string) string {
	parts := make([]string, 0, utf8.RuneCountInString(sequence))
	for _, r := range sequence {
		parts = append(parts, fmt.Sprintf("%X", r))
	}
	return strings.Join(parts, " ")
}

// describeSequence представляет последовательность кодовыми точками: сообщения
// об ошибках не должны зависеть от отображения эмодзи в терминале.
func describeSequence(sequence string) string {
	parts := make([]string, 0, utf8.RuneCountInString(sequence))
	for _, r := range sequence {
		if r <= 0xFFFF {
			parts = append(parts, fmt.Sprintf("%04X", r))
			continue
		}
		parts = append(parts, fmt.Sprintf("%06X", r))
	}
	if len(parts) == 0 {
		return "(пусто)"
	}
	return strings.Join(parts, " ")
}

// writeFileAtomically пишет результат через временный файл рядом с целевым и
// сохраняет режим существующего файла.
func writeFileAtomically(path string, data []byte) error {
	directory := filepath.Dir(path)
	mode := os.FileMode(0o644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}

	temporary, err := os.CreateTemp(directory, ".emoji-table-*")
	if err != nil {
		return err
	}
	temporaryName := temporary.Name()
	defer os.Remove(temporaryName)

	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Chmod(mode); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	return os.Rename(temporaryName, path)
}
