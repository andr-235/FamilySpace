# Gateway FamilySpace: production-сборка PWA на Node.js 24 и runtime на Caddy 2.
# Контекст сборки — корень репозитория: нужны web/ и deploy/gateway/Caddyfile.
#
#   docker build -f deploy/gateway/Dockerfile -t familyspace-gateway:task8-1 .
#
# Серверные переменные и секреты в стадии сборки не передаются: клиент получает
# только публичную конфигурацию из VITE_* переменных, которых здесь нет.

# Стадия 1: production-сборка статики PWA.
FROM node:24.22.3-bookworm-slim@sha256:dc26ae92c9fb15cf6b1d63e20f0944b2efe0f115b20e00be48fb23fceb061c54 AS web-build

# CI отключает интерактивные вопросы, COREPACK_ENABLE_DOWNLOAD_PROMPT — запрос
# на скачивание pnpm. Версию pnpm задаёт packageManager в web/package.json.
ENV CI=1 \
    COREPACK_ENABLE_DOWNLOAD_PROMPT=0

WORKDIR /build

RUN corepack enable

# Зависимости ставятся строго по lock-файлу; расхождение — ошибка сборки.
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN corepack pnpm install --frozen-lockfile --strict-peer-dependencies

# Исходники копируются после установки, чтобы слой зависимостей кэшировался.
# node_modules и dist из контекста исключены корневым .dockerignore.
COPY web/ ./
RUN corepack pnpm build \
    && test -f dist/index.html \
    && test -f dist/manifest.webmanifest \
    && test -f dist/sw.js

# Стадия 2: runtime — только production-статика и Caddyfile.
# Штатная команда образа запускает Caddy в foreground:
#   caddy run --config /etc/caddy/Caddyfile --adapter caddyfile
FROM caddy:2.11.9@sha256:4851e54a46b206517c574821bb5cc67f170d2156041e9fbc4c9193b45e84a75b AS gateway

COPY deploy/gateway/Caddyfile /etc/caddy/Caddyfile
COPY --from=web-build /build/dist/ /srv/

EXPOSE 80
