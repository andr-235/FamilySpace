#!/bin/sh
# Подготовка конфигурации S3 и запуск SeaweedFS.
#
# Шаблон s3.json не содержит секретов: ключи подставляются из переменных
# окружения при старте контейнера с JSON-экранированием, поэтому значения не
# попадают в аргументы процессов.
set -eu

config=/etc/seaweedfs/s3.json

sh /opt/familyspace/render-s3-config.sh /opt/familyspace/s3.json.tmpl "$config"

# /entrypoint.sh образа проверяет права на /data и запускает процесс от
# непривилегированного пользователя seaweed.
exec /entrypoint.sh server -s3 -s3.config="$config" -dir=/data
