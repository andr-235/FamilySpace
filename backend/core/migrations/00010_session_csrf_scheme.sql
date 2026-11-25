-- +goose Up
-- Схема сессионного CSRF (ADR 0014).
--
-- Старые сессии хранят случайный CSRF-токен, который невозможно восстановить
-- из SHA-256. Явный признак схемы позволяет отличить такую строку от сессии,
-- CSRF которой детерминированно выводится из сессионного секрета. Существующие
-- строки получают 'legacy' и переводятся лениво при первом чтении; новые
-- сессии сразу создаются в схеме 'derived'.

ALTER TABLE sessions
    ADD COLUMN csrf_scheme text NOT NULL DEFAULT 'legacy';

ALTER TABLE sessions
    ADD CONSTRAINT sessions_csrf_scheme_check
    CHECK (csrf_scheme IN ('legacy', 'derived'));

ALTER TABLE sessions
    ALTER COLUMN csrf_scheme SET DEFAULT 'derived';

-- +goose Down
-- Откат не предусмотрен: миграции только вперёд.
SELECT 1;
