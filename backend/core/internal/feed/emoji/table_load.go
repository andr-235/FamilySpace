package emoji

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// canonicalTable отображает точную официальную Unicode-последовательность на её
// каноническую fully-qualified форму.
var canonicalTable = parseTable(tableData)

// parseTable разбирает встроенный файл данных. Комментарии начинаются с "#",
// запись состоит из шестнадцатеричных кодовых точек ключа, необязательного "="
// и кодовых точек канонической формы. Отсутствие "=" означает, что ключ уже
// каноничен.
func parseTable(data string) map[string]string {
	table := make(map[string]string, EntryCount)
	for number, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		keyHex, valueHex, alias := strings.Cut(line, "=")
		key, err := decodeSequence(keyHex)
		if err != nil {
			panic(fmt.Sprintf("emoji: встроенная таблица, строка %d: %v", number+1, err))
		}
		value := key
		if alias {
			value, err = decodeSequence(valueHex)
			if err != nil {
				panic(fmt.Sprintf("emoji: встроенная таблица, строка %d: %v", number+1, err))
			}
		}
		table[key] = value
	}
	if len(table) != EntryCount {
		panic(fmt.Sprintf("emoji: во встроенной таблице %d записей, ожидалось %d", len(table), EntryCount))
	}
	return table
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
	if builder.Len() == 0 {
		return "", fmt.Errorf("пустая последовательность")
	}
	return builder.String(), nil
}
