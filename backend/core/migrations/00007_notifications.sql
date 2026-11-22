-- +goose Up
-- Внутриприложенческие уведомления этапа 2.
--
-- До этой миграции контракт GET /v1/notifications был объявлен в design, но
-- хранилища не существовало. Таблица минимальна: получатель, пространство,
-- тип события, безопасный JSON-контекст и время. Отметка прочтения не
-- хранится: продуктовая модель прямо не гарантирует факт прочтения.
--
-- space_id обнуляется при очистке пространства, а не удаляет уведомление
-- каскадом: исключённый аккаунт должен видеть причину и срок хранения в
-- export_only, пока живёт его собственное окно экспорта. Строка уведомления
-- удаляется вместе с аккаунтом.

CREATE TABLE notifications (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    space_id uuid REFERENCES spaces (id) ON DELETE SET NULL,
    kind text NOT NULL,
    payload jsonb NOT NULL DEFAULT '{}'::jsonb,
    created_at timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT notifications_kind_check
        CHECK (kind IN (
            'ownership_transfer_requested',
            'ownership_transfer_confirmed',
            'ownership_transfer_cancelled',
            'ownership_transfer_expired',
            'membership_excluded'
        )),
    CONSTRAINT notifications_payload_object_check
        CHECK (jsonb_typeof(payload) = 'object')
);

CREATE INDEX notifications_account_created_idx
    ON notifications (account_id, created_at DESC, id DESC);

-- +goose Down
-- Откат не предусмотрен: миграции только вперёд.
SELECT 1;
