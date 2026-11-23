-- +goose Up
-- Уведомления жизненного цикла удаления пространства.
--
-- Раздел 8 добавляет два события: запуск удаления и отмену до начала очистки.
-- Тип уведомления хранится в notifications.kind, поэтому перечисление
-- расширяется новой версией миграции, а не изменением уже применённой 00007.
-- Payload остаётся безопасным JSON-объектом: срок очистки в UTC или причина
-- отмены, без логинов, имён, токенов и идентификаторов аккаунтов.

ALTER TABLE notifications
    DROP CONSTRAINT notifications_kind_check;

ALTER TABLE notifications
    ADD CONSTRAINT notifications_kind_check
        CHECK (kind IN (
            'ownership_transfer_requested',
            'ownership_transfer_confirmed',
            'ownership_transfer_cancelled',
            'ownership_transfer_expired',
            'membership_excluded',
            'space_deletion_started',
            'space_deletion_cancelled'
        ));

-- +goose Down
-- Откат не предусмотрен: миграции только вперёд.
SELECT 1;
