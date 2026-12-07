package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Ошибки конвейера диагностики намеренно не содержат исходного текста:
// вызывающий слой печатает только безопасную категорию.
var (
	errDiagFilterRejected = errors.New("diagnostics: filter recheck rejected")
	errDiagLimit          = errors.New("diagnostics: limit exceeded")
	errDiagBudget         = errors.New("diagnostics: budget exhausted")
	errDiagUnavailable    = errors.New("diagnostics: source unavailable")
	errDiagCommand        = errors.New("diagnostics: command failed")
)

type diagRegexRule struct {
	re   *regexp.Regexp
	repl string
}

// diagFilterRules применяется к каждой полной строке. Секреты сортируются по
// длине, чтобы короткое значение не разрушало длинное до его замены.
type diagFilterRules struct {
	secrets          []string
	markers          []string
	redact           []diagRegexRule
	forbidden        []*regexp.Regexp
	forbiddenCompact []*regexp.Regexp
	maxSecretLen     int
}

func newDiagFilterRules(secrets, markers []string) *diagFilterRules {
	uniq := make(map[string]struct{}, len(secrets))
	clean := make([]string, 0, len(secrets))
	for _, secret := range secrets {
		if len(secret) < 4 {
			continue
		}
		if _, ok := uniq[secret]; ok {
			continue
		}
		uniq[secret] = struct{}{}
		clean = append(clean, secret)
	}
	sort.Slice(clean, func(i, j int) bool {
		if len(clean[i]) != len(clean[j]) {
			return len(clean[i]) > len(clean[j])
		}
		return clean[i] < clean[j]
	})
	markerSet := make(map[string]struct{}, len(markers))
	cleanMarkers := make([]string, 0, len(markers))
	for _, marker := range markers {
		if marker == "" {
			continue
		}
		if _, ok := markerSet[marker]; ok {
			continue
		}
		markerSet[marker] = struct{}{}
		cleanMarkers = append(cleanMarkers, marker)
	}
	maxLen := 1
	for _, secret := range clean {
		if len(secret) > maxLen {
			maxLen = len(secret)
		}
	}
	return &diagFilterRules{
		secrets:          clean,
		markers:          cleanMarkers,
		redact:           diagRedactRules(),
		forbidden:        diagForbiddenPatterns(8),
		forbiddenCompact: diagForbiddenPatterns(20),
		maxSecretLen:     maxLen,
	}
}

func mustRegexp(pattern string) *regexp.Regexp {
	return regexp.MustCompile(pattern)
}

// diagRedactRules — дополнительные правила поверх известных значений.
// Они закрывают DSN, заголовки, токены, идентификаторы и SQL-литералы,
// которые не были известны заранее.
func diagRedactRules() []diagRegexRule {
	return []diagRegexRule{
		// Ключ может быть в кавычках (JSON-журнал Caddy), а значение — строкой
		// или массивом строк, поэтому кавычки входят в шаблон.
		{mustRegexp(`(?i)("?)(set-cookie|cookie|authorization|x-csrf-token)("?)\s*:\s*(?:\[[^\]]*\]|"(?:[^"\\]|\\.)*"|[^\r\n]+)`), `${2}: {secret}`},
		{mustRegexp(`(?i)(csrf[_-]?token)\s*[:=]\s*[^\r\n,}]+`), `${1}: {secret}`},
		// fs_csrf/fs_session не покрываются общими правилами: значение —
		// base64url, а не hex, и встречается внутри строки cookie.
		{mustRegexp(`(?i)\b(fs_csrf|fs_session)=[^\s;,}"]+`), `${1}={secret}`},
		{mustRegexp(`(?i)("?(?:password|passwd|pwd|password_hash|hash|secret|token|access_key|secret_key|session|recovery_code)"?\s*[:=]\s*)("(?:[^"\\]|\\.)*"|'[^']*'|[^\s,;}]+)`), `${1}"{secret}"`},
		{mustRegexp(`(?i)(aws_secret_access_key|aws_access_key_id|s3_secret_key|s3_access_key|x-amz-security-token)\s*[:=]\s*[^\s",}]+`), `${1}: {secret}`},
		{mustRegexp(`(?i)\b(postgres(?:ql)?|redis|mysql|mongodb|amqp|s3)://[^\s"'<>]+`), `${1}://{secret}`},
		{mustRegexp(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`), `${1} {secret}`},
		{mustRegexp(`\beyJ[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\.[A-Za-z0-9_-]{5,}\b`), `{token}`},
		{mustRegexp(`\$argon2(?:id|i|d)\$[^\s"']+`), `{hash}`},
		{mustRegexp(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`), `{id}`},
		{mustRegexp(`\b[0-9a-fA-F]{32,}\b`), `{hash}`},
		{mustRegexp(`\bexports/[A-Za-z0-9._~%/-]+`), `{object_key}`},
		{mustRegexp(`(?i)(\bhttps?://)[^/\s:@]+:[^/\s@]+@`), `${1}{secret}@`},
		{mustRegexp(`(?i)([?&](?:token|csrf_token|password|secret|session|code)=)[^&\s"]+`), `${1}{secret}`},
		{mustRegexp(`\b[\w.+-]+@[\w.-]+\.[A-Za-z]{2,}\b`), `{email}`},
		{mustRegexp(`(?i)("?(?:login|display_name|name)"?\s*[:=]\s*)("(?:[^"\\]|\\.)*"|'[^']*'|[^\r\n,;}]+)`), `${1}"{secret}"`},
		{mustRegexp(`'(?:[^']|'')*'`), `'{literal}'`},
		{mustRegexp(`\$\d+`), `{param}`},
	}
}

// diagForbiddenPatterns — независимая проверка уже отфильтрованного текста.
// Это fail-closed контроль известных классов данных, а не обнаружение любых
// секретов. bearerMin=20 для склейки без переводов строк: иначе прозаическое
// «Bearer token» в конце строки и метка времени в следующей дают ложное
// совпадение и систематически отбрасывают журнал хранилища.
func diagForbiddenPatterns(bearerMin int) []*regexp.Regexp {
	bearerPattern := fmt.Sprintf(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{%d,}`, bearerMin)
	return []*regexp.Regexp{
		mustRegexp(`(?i)\b(postgres|postgresql|redis|mysql|mongodb|amqp|s3)://[^\s{][^\s]*`),
		mustRegexp(bearerPattern),
		mustRegexp(`(?i)"?(authorization|cookie|set-cookie|x-csrf-token)"?\s*[:=]\s*[^\s{"]`),
		mustRegexp(`(?i)\b(fs_csrf|fs_session)=\S{4,}`),
		mustRegexp(`(?i)(password|passwd|pwd|secret|token|csrf[_-]?token|session|access_key|secret_key)\s*[:=]\s*["']?[^\s"',;{}]{4,}`),
		mustRegexp(`\beyJ[A-Za-z0-9_-]{10,}\.`),
		mustRegexp(`\$argon2(?:id|i|d)\$`),
		mustRegexp(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`),
		mustRegexp(`\b[0-9a-fA-F]{32,}\b`),
		mustRegexp(`\bexports/[A-Za-z0-9._~%/-]{8,}`),
		mustRegexp(`-----BEGIN [A-Z ]*PRIVATE KEY-----`),
		mustRegexp(`(?i)\b(select\s+[^\n]+\s+from|insert\s+into|update\s+[a-z_]+\s+set|delete\s+from)\b`),
	}
}

// sanitizeLine заменяет известные секреты, маркеры и запрещённые шаблоны.
// Строка обрабатывается целиком: разбиение на фрагменты запрещено.
func (r *diagFilterRules) sanitizeLine(line string) string {
	for _, secret := range r.secrets {
		if strings.Contains(line, secret) {
			line = strings.ReplaceAll(line, secret, "{secret}")
		}
	}
	for _, marker := range r.markers {
		if strings.Contains(line, marker) {
			line = strings.ReplaceAll(line, marker, "{marker}")
		}
	}
	for _, rule := range r.redact {
		line = rule.re.ReplaceAllString(line, rule.repl)
	}
	return line
}

func (r *diagFilterRules) containsKnown(text string) bool {
	for _, secret := range r.secrets {
		if strings.Contains(text, secret) {
			return true
		}
	}
	for _, marker := range r.markers {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

func (r *diagFilterRules) containsForbidden(text string) bool {
	return matchAny(r.forbidden, text)
}

func (r *diagFilterRules) containsCompactForbidden(text string) bool {
	return matchAny(r.forbiddenCompact, text)
}

func matchAny(patterns []*regexp.Regexp, text string) bool {
	for _, pattern := range patterns {
		if pattern.MatchString(text) {
			return true
		}
	}
	return false
}

// diagFilterWriter принимает поток, не разрезает длинную строку на
// самостоятельно фильтруемые фрагменты и пишет только отфильтрованный текст.
type diagFilterWriter struct {
	mu         sync.Mutex
	dst        io.Writer
	rules      *diagFilterRules
	extract    func(string) (string, bool)
	maxLine    int
	maxInput   int64
	maxOutput  int64
	input      int64
	output     int64
	line       []byte
	discard    bool
	truncated  bool
	outputFull bool
	err        error
}

func newDiagFilterWriter(dst io.Writer, rules *diagFilterRules, extract func(string) (string, bool), maxInput, maxOutput int64, maxLine int) *diagFilterWriter {
	return &diagFilterWriter{
		dst:       dst,
		rules:     rules,
		extract:   extract,
		maxLine:   maxLine,
		maxInput:  maxInput,
		maxOutput: maxOutput,
		line:      make([]byte, 0, maxLine),
	}
}

func (w *diagFilterWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.err != nil {
		return 0, w.err
	}
	remaining := p
	for len(remaining) > 0 {
		idx := bytes.IndexByte(remaining, '\n')
		var chunk []byte
		if idx >= 0 {
			chunk = remaining[:idx+1]
			remaining = remaining[idx+1:]
		} else {
			chunk = remaining
			remaining = nil
		}
		if w.input+int64(len(chunk)) > w.maxInput {
			w.truncated = true
			w.discard = true
			w.line = w.line[:0]
			if idx >= 0 {
				w.discard = false
			}
			continue
		}
		w.input += int64(len(chunk))
		if w.discard {
			if idx >= 0 {
				w.discard = false
			}
			continue
		}
		if len(w.line)+len(chunk) > w.maxLine {
			// Слишком длинная строка не разрезается: она пропускается целиком.
			w.truncated = true
			w.discard = true
			w.line = w.line[:0]
			if idx >= 0 {
				w.discard = false
			}
			continue
		}
		w.line = append(w.line, chunk...)
		if idx >= 0 {
			w.emit(w.line)
			w.line = w.line[:0]
		}
	}
	return len(p), nil
}

func (w *diagFilterWriter) finish() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.line) > 0 && !w.discard {
		w.emit(w.line)
		w.line = w.line[:0]
	}
}

func (w *diagFilterWriter) emit(line []byte) {
	if w.err != nil || w.outputFull {
		return
	}
	text := string(line)
	if w.extract != nil {
		var ok bool
		text, ok = w.extract(text)
		if !ok {
			return
		}
	}
	text = w.rules.sanitizeLine(text)
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	if w.output+int64(len(text)) > w.maxOutput {
		w.truncated = true
		w.outputFull = true
		return
	}
	if _, err := io.WriteString(w.dst, text); err != nil {
		w.err = err
		return
	}
	w.output += int64(len(text))
}

// pgTimestampRe и pgSeverityRe выделяют только разрешённые поля журнала
// PostgreSQL. Текст SQL, DETAIL, HINT и CONTEXT не сохраняется вовсе.
var (
	pgTimestampRe = mustRegexp(`^(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?: [A-Z]{2,5}| UTC)?)\s+`)
	pgSeverityRe  = mustRegexp(`\b(LOG|ERROR|FATAL|PANIC|WARNING|NOTICE):`)
	pgSQLStateRe  = mustRegexp(`(?i)sqlstate[:= ]+([0-9A-Z]{5})`)
)

var pgSafePhrases = []string{
	"database system is ready to accept connections",
	"database system is shutting down",
	"database system was shut down",
	"starting postgresql",
	"listening on",
	"checkpoint",
	"automatic recovery",
	"received fast shutdown request",
	"received sigterm",
	"ending log output",
}

// postgresExtract оставляет время, уровень, SQLSTATE и безопасный факт
// состояния. Всё остальное, включая SQL и параметры, отбрасывается.
func postgresExtract(line string) (string, bool) {
	trimmed := strings.TrimRight(line, "\r\n")
	timestamp := ""
	if match := pgTimestampRe.FindStringSubmatch(trimmed); match != nil {
		timestamp = match[1]
	}
	severityMatch := pgSeverityRe.FindStringSubmatch(trimmed)
	if severityMatch == nil {
		return "", false
	}
	severity := strings.ToUpper(severityMatch[1])
	parts := make([]string, 0, 3)
	if timestamp != "" {
		parts = append(parts, timestamp)
	}
	parts = append(parts, severity)
	if match := pgSQLStateRe.FindStringSubmatch(trimmed); match != nil {
		parts = append(parts, "sqlstate="+match[1])
	}
	lower := strings.ToLower(trimmed)
	for _, phrase := range pgSafePhrases {
		if strings.Contains(lower, phrase) {
			parts = append(parts, "event="+strings.ReplaceAll(phrase, " ", "_"))
			break
		}
	}
	return strings.Join(parts, " "), true
}

var diagNewlineStripper = strings.NewReplacer("\n", "", "\r", "")

// verifyDiagFile повторно проверяет уже отфильтрованный файл. Проверка идёт с
// перекрытием соседних строк и без учёта переводов строк: известное значение
// или запрещённый шаблон, разделённый между фрагментами, не остаётся
// незамеченным. Совпадение означает отказ от артефакта.
func verifyDiagFile(path string, rules *diagFilterRules) error {
	file, err := openReadOnly(path)
	if err != nil {
		return err
	}
	defer file.Close()

	const overlap = 4096
	reader := bufio.NewReaderSize(file, 64<<10)
	carry := ""
	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			check := carry + line
			compact := diagNewlineStripper.Replace(check)
			if rules.containsKnown(check) || rules.containsKnown(compact) ||
				rules.containsForbidden(check) || rules.containsCompactForbidden(compact) {
				return errDiagFilterRejected
			}
			keep := rules.maxSecretLen - 1
			if keep < overlap {
				keep = overlap
			}
			if keep > len(check) {
				keep = len(check)
			}
			carry = check[len(check)-keep:]
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return readErr
		}
	}
	return nil
}

func diagStatusIsOmission(status string) bool {
	switch status {
	case diagStatusOmittedLimit, diagStatusOmittedBudget, diagStatusOmittedFilter,
		diagStatusOmittedDisk, diagStatusTimeout, diagStatusError:
		return true
	default:
		return false
	}
}

func diagSafeWarn(status string) string {
	switch status {
	case diagStatusOmittedBudget:
		return "артефакт пропущен по общему бюджету"
	case diagStatusOmittedLimit:
		return "артефакт пропущен по лимиту"
	case diagStatusOmittedFilter:
		return "артефакт пропущен: повторная проверка не подтвердила фильтрацию"
	case diagStatusOmittedDisk:
		return "артефакт пропущен: недостаточно места"
	case diagStatusTimeout:
		return "артефакт пропущен по таймауту команды"
	case diagStatusUnavailable:
		return "источник недоступен"
	case diagStatusTruncated:
		return "артефакт усечён по лимиту"
	default:
		return fmt.Sprintf("артефакт не сохранён (%s)", status)
	}
}
