-- +goose Up
-- Безопасный аудит: строгий allowlist событий и metadata, срок хранения
-- 90 суток и индекс по времени для фоновой очистки.
--
-- Ограничение 00005 проверяло только имена ключей metadata. Значения
-- оставались обязанностью слоя записи и могли содержать произвольный текст.
-- Здесь контракт становится полным: для каждого события разрешён точный набор
-- полей и закрытый набор значений.

ALTER TABLE audit_events DROP CONSTRAINT audit_events_event_check;
ALTER TABLE audit_events DROP CONSTRAINT audit_events_outcome_check;
ALTER TABLE audit_events DROP CONSTRAINT audit_events_metadata_check;
DROP FUNCTION fs_audit_metadata_is_safe(jsonb);

-- +goose StatementBegin
CREATE FUNCTION fs_audit_metadata_is_safe(event_name text, metadata jsonb)
RETURNS boolean
LANGUAGE sql
IMMUTABLE
AS $$
    SELECT CASE
        WHEN metadata IS NULL OR jsonb_typeof(metadata) <> 'object' THEN false
        WHEN event_name = 'membership_ended' THEN
            metadata IN ('{"reason":"left"}'::jsonb, '{"reason":"excluded"}'::jsonb)
        WHEN event_name = 'ownership_transfer_initiated' THEN
            metadata = '{"target":"second_member"}'::jsonb
        WHEN event_name = 'ownership_transfer_confirmed' THEN
            metadata = '{"role":"owner"}'::jsonb
        WHEN event_name = 'ownership_transfer_expired' THEN
            metadata = '{"reason":"expired"}'::jsonb
        WHEN event_name = 'ownership_transfer_cancelled' THEN
            metadata IN (
                '{"reason":"cancelled"}'::jsonb,
                '{"reason":"expired"}'::jsonb,
                '{"reason":"password_change"}'::jsonb,
                '{"reason":"recovery_code"}'::jsonb,
                '{"reason":"recovery_password"}'::jsonb,
                '{"by":"owner"}'::jsonb,
                '{"by":"target"}'::jsonb
            )
        WHEN event_name = 'space_deletion_started' THEN
            metadata = '{"purge_days":720}'::jsonb
        WHEN event_name = 'space_deletion_cancelled' THEN
            metadata = '{"reason":"cancelled"}'::jsonb
        WHEN event_name = 'space_purge_started' THEN
            metadata = '{}'::jsonb
        WHEN event_name = 'owner_recover' THEN
            metadata = '{"source":"local_cli","target":"current_owner"}'::jsonb
        ELSE false
    END;
$$;
-- +goose StatementEnd

-- Исторические строки, записанные до строгого allowlist, могут не проходить
-- новый контракт: неизвестное событие, неверный outcome, NULL или произвольные
-- поля metadata. Обезличить неизвестное значение нельзя, поэтому такие
-- события удаляются до добавления ограничений: закрытый аудит не должен
-- сохранять потенциальный персональный текст даже временно. Свежая схема
-- этот блок не затрагивает.
DELETE FROM audit_events
WHERE event NOT IN (
        'membership_ended',
        'ownership_transfer_initiated',
        'ownership_transfer_confirmed',
        'ownership_transfer_expired',
        'ownership_transfer_cancelled',
        'space_deletion_started',
        'space_deletion_cancelled',
        'space_purge_started',
        'owner_recover'
    )
    OR NOT (
        (event = 'membership_ended' AND outcome IN ('left', 'excluded'))
        OR (event <> 'membership_ended' AND outcome = 'success')
    );

DELETE FROM audit_events
WHERE NOT fs_audit_metadata_is_safe(event, metadata);

ALTER TABLE audit_events ADD CONSTRAINT audit_events_event_check CHECK (
    event IN (
        'membership_ended',
        'ownership_transfer_initiated',
        'ownership_transfer_confirmed',
        'ownership_transfer_expired',
        'ownership_transfer_cancelled',
        'space_deletion_started',
        'space_deletion_cancelled',
        'space_purge_started',
        'owner_recover'
    )
);

ALTER TABLE audit_events ADD CONSTRAINT audit_events_outcome_check CHECK (
    (event = 'membership_ended' AND outcome IN ('left', 'excluded'))
    OR (event <> 'membership_ended' AND outcome = 'success')
);

ALTER TABLE audit_events ADD CONSTRAINT audit_events_metadata_check
    CHECK (fs_audit_metadata_is_safe(event, metadata));

-- Порог retention сравнивается с at, поэтому индекс обслуживает и очистку,
-- и выборку по времени.
CREATE INDEX audit_events_at_idx ON audit_events (at);

-- +goose Down
-- Откат не предусмотрен: миграции только вперёд.
SELECT 1;
