#!/bin/sh
# Регрессионные тесты подстановки S3-ключей в шаблон конфигурации.
#
# Запуск внутри образа хранилища (тот же shell и awk, что и в рантайме):
#   docker run --rm --entrypoint sh \
#     -v "${PWD}/deploy/storage:/opt/familyspace:ro" \
#     chrislusf/seaweedfs:4.54 /opt/familyspace/render-s3-config-test.sh
set -eu

script_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
renderer="$script_dir/render-s3-config.sh"
template="$script_dir/s3.json.tmpl"
workdir=$(mktemp -d)
trap 'rm -rf "$workdir"' EXIT

failures=0

fail() {
	printf 'FAIL: %s\n' "$1" >&2
	failures=$((failures + 1))
}

render() {
	S3_ACCESS_KEY=$1 S3_SECRET_KEY=$2 sh "$renderer" "$template" "$workdir/config.json"
}

json_value() {
	sed -n "s/^[[:space:]]*\"$1\": \(.*\)$/\1/p" "$workdir/config.json" | sed 's/,$//'
}

expect() {
	name=$1
	access=$2
	secret=$3
	want_access=$4
	want_secret=$5

	if ! render "$access" "$secret"; then
		fail "$name: рендеринг завершился ошибкой"
		return
	fi

	got_access=$(json_value accessKey)
	got_secret=$(json_value secretKey)

	if [ "$got_access" != "$want_access" ]; then
		fail "$name: accessKey = $got_access, ожидалось $want_access"
		return
	fi
	if [ "$got_secret" != "$want_secret" ]; then
		fail "$name: secretKey = $got_secret, ожидалось $want_secret"
		return
	fi
	printf 'ok: %s\n' "$name"
}

expect "обычные ключи" \
	"local-only-s3-access-key" "local-only-s3-secret-key" \
	'"local-only-s3-access-key"' '"local-only-s3-secret-key"'

expect "кавычки" \
	'key"quote' 'secret"quote' \
	'"key\"quote"' '"secret\"quote"'

expect "обратные слеши" \
	'key\slash' 'secret\slash' \
	'"key\\slash"' '"secret\\slash"'

expect "амперсанды" \
	'key&value' 'secret&value' \
	'"key&value"' '"secret&value"'

expect "смешанные специальные символы" \
	'k"e\y&x' 's"e\c&r' \
	'"k\"e\\y&x"' '"s\"e\\c&r"'

expect "перевод строки" \
	"$(printf 'line1\nline2')" "secret" \
	'"line1\nline2"' '"secret"'

expect "табуляция" \
	"$(printf 'a\tb')" "secret" \
	'"a\tb"' '"secret"'

expect "управляющий символ" \
	"$(printf 'a\001b')" "secret" \
	'"a\u0001b"' '"secret"'

expect "значение совпадает с placeholder" \
	'__S3_SECRET_KEY__' 's3cr3t' \
	'"__S3_SECRET_KEY__"' '"s3cr3t"'

expect "кириллица и кавычки" \
	'ключ"значение' 'секрет' \
	'"ключ\"значение"' '"секрет"'

# Пустые ключи: рендеринг обязан завершиться ошибкой.
if render "" "secret" 2>/dev/null; then
	fail "пустой S3_ACCESS_KEY принят"
else
	printf 'ok: пустой S3_ACCESS_KEY отклонён\n'
fi

if render "access" "" 2>/dev/null; then
	fail "пустой S3_SECRET_KEY принят"
else
	printf 'ok: пустой S3_SECRET_KEY отклонён\n'
fi

# Структура файла: шаблон не должен быть повреждён.
render "access" "secret"
line_count=$(wc -l < "$workdir/config.json" | tr -d ' ')
if [ "$line_count" != "14" ]; then
	fail "число строк = $line_count, ожидалось 14"
fi
if [ "$(head -n 1 "$workdir/config.json")" != "{" ]; then
	fail "первая строка не открывает JSON-объект"
fi
if [ "$(tail -n 1 "$workdir/config.json")" != "}" ]; then
	fail "последняя строка не закрывает JSON-объект"
fi
if grep -q '__S3_ACCESS_KEY__\|__S3_SECRET_KEY__' "$workdir/config.json"; then
	fail "в конфигурации остался placeholder"
fi

if [ "$failures" -ne 0 ]; then
	printf '\nПровалено проверок: %d\n' "$failures" >&2
	exit 1
fi

printf '\nВсе проверки пройдены\n'
