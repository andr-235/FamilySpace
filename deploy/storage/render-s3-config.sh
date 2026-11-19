#!/bin/sh
# Формирование конфигурации S3 из шаблона с JSON-экранированием ключей.
#
# Значения S3_ACCESS_KEY и S3_SECRET_KEY подставляются байт-в-байт: кавычки,
# обратные слеши, амперсанды и управляющие символы попадают в JSON только в
# экранированном виде. Регулярные подстановки sed/awk sub() для этого не
# используются, потому что трактуют & и \ в замещающей строке особым образом.
set -eu

template=${1:-/opt/familyspace/s3.json.tmpl}
output=${2:-/etc/seaweedfs/s3.json}

: "${S3_ACCESS_KEY:?S3_ACCESS_KEY is required}"
: "${S3_SECRET_KEY:?S3_SECRET_KEY is required}"

mkdir -p "$(dirname "$output")"
temporary="${output}.tmp"

awk '
BEGIN {
	access_placeholder = "__S3_ACCESS_KEY__"
	secret_placeholder = "__S3_SECRET_KEY__"

	# Управляющие символы JSON: короткие формы и \u00XX для остальных.
	for (code = 1; code < 32; code++) {
		control[sprintf("%c", code)] = sprintf("\\u%04x", code)
	}
	control["\t"] = "\\t"
	control["\n"] = "\\n"
	control["\r"] = "\\r"
}

function json_escape(value,    out, position, length_value, character) {
	out = ""
	length_value = length(value)
	for (position = 1; position <= length_value; position++) {
		character = substr(value, position, 1)
		if (character == "\\") out = out "\\\\"
		else if (character == "\"") out = out "\\\""
		else if (character in control) out = out control[character]
		else out = out character
	}
	return out
}

{
	line = $0
	result = ""
	while (1) {
		access_position = index(line, access_placeholder)
		secret_position = index(line, secret_placeholder)
		if (access_position == 0 && secret_position == 0) break
		if (secret_position == 0 || (access_position > 0 && access_position < secret_position)) {
			result = result substr(line, 1, access_position - 1) json_escape(ENVIRON["S3_ACCESS_KEY"])
			line = substr(line, access_position + length(access_placeholder))
		} else {
			result = result substr(line, 1, secret_position - 1) json_escape(ENVIRON["S3_SECRET_KEY"])
			line = substr(line, secret_position + length(secret_placeholder))
		}
	}
	print result line
}
' "$template" > "$temporary"

mv "$temporary" "$output"
chmod 0644 "$output"
