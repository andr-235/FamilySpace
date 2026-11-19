#!/bin/sh
# Создание изолированных баз и ролей FamilySpace.
#
# Скрипт выполняется официальным entrypoint PostgreSQL только при инициализации
# пустого PGDATA. Пароли приходят из переменных окружения и передаются в psql
# через -v, поэтому SQL с паролями в репозитории отсутствует.
set -eu

: "${CORE_DB_PASSWORD:?CORE_DB_PASSWORD is required}"
: "${CHAT_DB_PASSWORD:?CHAT_DB_PASSWORD is required}"

psql --username "$POSTGRES_USER" --dbname postgres --set ON_ERROR_STOP=1 \
	--variable core_password="$CORE_DB_PASSWORD" \
	--variable chat_password="$CHAT_DB_PASSWORD" <<'EOSQL'
SELECT format('CREATE ROLE %I LOGIN PASSWORD %L', 'familyspace_core', :'core_password')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'familyspace_core')\gexec

SELECT format('CREATE ROLE %I LOGIN PASSWORD %L', 'familyspace_chat', :'chat_password')
WHERE NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'familyspace_chat')\gexec

SELECT format('CREATE DATABASE %I OWNER %I', 'familyspace', 'familyspace_core')
WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'familyspace')\gexec

SELECT format('CREATE DATABASE %I OWNER %I', 'familyspace_chat', 'familyspace_chat')
WHERE NOT EXISTS (SELECT 1 FROM pg_database WHERE datname = 'familyspace_chat')\gexec

REVOKE CONNECT ON DATABASE familyspace FROM PUBLIC;
REVOKE CONNECT ON DATABASE familyspace_chat FROM PUBLIC;

GRANT CONNECT ON DATABASE familyspace TO familyspace_core;
GRANT CONNECT ON DATABASE familyspace_chat TO familyspace_chat;
EOSQL
