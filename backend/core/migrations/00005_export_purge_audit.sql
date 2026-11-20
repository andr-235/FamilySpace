-- +goose Up
-- Экспорт, манифест очистки S3 и аудит.

CREATE TABLE export_artifacts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    token_hash bytea NOT NULL,
    object_key text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    downloaded_at timestamptz,
    state text NOT NULL,
    CONSTRAINT export_artifacts_state_check
        CHECK (state IN ('ready', 'downloaded', 'expired')),
    CONSTRAINT export_artifacts_token_hash_check CHECK (octet_length(token_hash) = 32),
    CONSTRAINT export_artifacts_token_hash_key UNIQUE (token_hash),
    CONSTRAINT export_artifacts_object_key_key UNIQUE (object_key),
    CONSTRAINT export_artifacts_object_key_check CHECK (btrim(object_key) <> ''),
    CONSTRAINT export_artifacts_expiry_check CHECK (expires_at > created_at),
    -- Скачивание одноразово по контракту: государство state/downloaded_at
    -- структурно разделяет готовый и уже выданный артефакт. Гарантия
    -- ровно одной выдачи обеспечивается условным UPDATE в задаче 7.2.
    CONSTRAINT export_artifacts_downloaded_check
        CHECK (
            (state <> 'downloaded' OR downloaded_at IS NOT NULL)
            AND (state <> 'ready' OR downloaded_at IS NULL)
            AND (downloaded_at IS NULL OR downloaded_at >= created_at)
        )
);

CREATE INDEX export_artifacts_account_id_idx ON export_artifacts (account_id);
CREATE INDEX export_artifacts_expires_at_idx ON export_artifacts (expires_at);

-- Манифест объектов S3. Составной первичный ключ делает повторное
-- перечисление идемпотентным: ON CONFLICT не создаёт дубликатов и не должен
-- сбрасывать уже проставленный deleted_at (обязанность задачи 8.6).
CREATE TABLE purge_objects (
    space_id uuid NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    object_key text NOT NULL,
    deleted_at timestamptz,
    CONSTRAINT purge_objects_pkey PRIMARY KEY (space_id, object_key),
    CONSTRAINT purge_objects_object_key_check CHECK (btrim(object_key) <> '')
);

-- Минимальное структурное ограничение metadata: плоский JSON-объект со
-- скалярными значениями и без ключей, которые обозначают секреты или личные
-- идентификаторы. Значения проверить этим ограничением нельзя: запрет
-- секретов в значениях остаётся обязанностью слоя записи аудита (9.3–9.4).
-- +goose StatementBegin
CREATE FUNCTION fs_audit_metadata_is_safe(metadata jsonb)
RETURNS boolean
LANGUAGE sql
IMMUTABLE
AS $$
    SELECT CASE
        WHEN metadata IS NULL THEN true
        WHEN jsonb_typeof(metadata) <> 'object' THEN false
        WHEN EXISTS (
            SELECT 1
            FROM jsonb_each(metadata) AS entry (key, value)
            WHERE entry.key ~* '(password|passwd|pwd|hash|token|secret|code|cookie|session|login|e-?mail|phone|user[_-]?agent|name)'
               OR entry.key ~* '(^|[_-])ip([_-]|$)'
               OR jsonb_typeof(entry.value) NOT IN ('string', 'number', 'boolean', 'null')
        ) THEN false
        ELSE true
    END;
$$;
-- +goose StatementEnd

CREATE TABLE audit_events (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    at timestamptz NOT NULL DEFAULT now(),
    event text NOT NULL,
    space_id uuid REFERENCES spaces (id) ON DELETE CASCADE,
    actor_membership_id uuid REFERENCES memberships (id) ON DELETE SET NULL,
    outcome text NOT NULL,
    metadata jsonb,
    CONSTRAINT audit_events_event_check CHECK (btrim(event) <> ''),
    CONSTRAINT audit_events_outcome_check CHECK (btrim(outcome) <> ''),
    CONSTRAINT audit_events_metadata_check CHECK (fs_audit_metadata_is_safe(metadata))
);

CREATE INDEX audit_events_space_id_idx ON audit_events (space_id);
CREATE INDEX audit_events_actor_membership_id_idx ON audit_events (actor_membership_id);

-- +goose Down
-- Откат не предусмотрен: миграции только вперёд.
SELECT 1;
