#!/bin/sh
# Подготовка конфигурации S3 и запуск SeaweedFS.
#
# Шаблон s3.json не содержит секретов: ключи подставляются из переменных
# окружения при старте контейнера. Подстановка выполняется awk по ENVIRON,
# поэтому значения не попадают в аргументы процессов.
set -eu

: "${S3_ACCESS_KEY:?S3_ACCESS_KEY is required}"
: "${S3_SECRET_KEY:?S3_SECRET_KEY is required}"

template=/opt/familyspace/s3.json.tmpl
config=/etc/seaweedfs/s3.json

mkdir -p /etc/seaweedfs
awk '{
	sub(/__S3_ACCESS_KEY__/, ENVIRON["S3_ACCESS_KEY"]);
	sub(/__S3_SECRET_KEY__/, ENVIRON["S3_SECRET_KEY"]);
	print
}' "$template" > "$config"
chmod 0644 "$config"

# /entrypoint.sh образа проверяет права на /data и запускает процесс от
# непривилегированного пользователя seaweed.
exec /entrypoint.sh server -s3 -s3.config="$config" -dir=/data
