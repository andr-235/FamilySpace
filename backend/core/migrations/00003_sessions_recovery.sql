-- +goose Up
-- Серверные сессии, резервные коды и краткоживущие recovery grants.
--
-- В базе хранятся только SHA-256 хеши (32 байта): сырые токены и коды
-- существуют лишь у клиента. Все дочерние строки удаляются каскадно вместе с
-- аккаунтом, поэтому очистка аккаунта не оставляет действующего доступа.

CREATE TABLE sessions (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    token_hash bytea NOT NULL,
    csrf_token_hash bytea NOT NULL,
    scope text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    absolute_expires_at timestamptz NOT NULL,
    revoked_at timestamptz,
    revoked_reason text,
    CONSTRAINT sessions_scope_check CHECK (scope IN ('full', 'export_only')),
    CONSTRAINT sessions_token_hash_check CHECK (octet_length(token_hash) = 32),
    CONSTRAINT sessions_csrf_token_hash_check CHECK (octet_length(csrf_token_hash) = 32),
    CONSTRAINT sessions_token_hash_key UNIQUE (token_hash),
    CONSTRAINT sessions_activity_check CHECK (last_seen_at >= created_at),
    CONSTRAINT sessions_expiry_check CHECK (absolute_expires_at > created_at),
    CONSTRAINT sessions_last_seen_check CHECK (last_seen_at <= absolute_expires_at),
    CONSTRAINT sessions_revoked_check
        CHECK (revoked_reason IS NULL
               OR (revoked_at IS NOT NULL AND btrim(revoked_reason) <> ''))
);

CREATE INDEX sessions_account_id_idx ON sessions (account_id);
CREATE INDEX sessions_absolute_expires_at_idx ON sessions (absolute_expires_at);

CREATE TABLE recovery_codes (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    code_hash bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    used_at timestamptz,
    CONSTRAINT recovery_codes_code_hash_check CHECK (octet_length(code_hash) = 32),
    CONSTRAINT recovery_codes_code_hash_key UNIQUE (code_hash),
    CONSTRAINT recovery_codes_used_at_check
        CHECK (used_at IS NULL OR used_at >= created_at)
);

CREATE INDEX recovery_codes_account_id_idx ON recovery_codes (account_id);

CREATE TABLE recovery_grants (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    account_id uuid NOT NULL REFERENCES accounts (id) ON DELETE CASCADE,
    token_hash bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    state text NOT NULL,
    -- Перечисление состояний выведено из жизненного цикла design: grant живёт
    -- 15 минут, гасится один раз и может истечь.
    CONSTRAINT recovery_grants_state_check CHECK (state IN ('active', 'used', 'expired')),
    CONSTRAINT recovery_grants_token_hash_check CHECK (octet_length(token_hash) = 32),
    CONSTRAINT recovery_grants_token_hash_key UNIQUE (token_hash),
    CONSTRAINT recovery_grants_expiry_check CHECK (expires_at > created_at),
    CONSTRAINT recovery_grants_used_at_check
        CHECK (used_at IS NULL OR used_at >= created_at),
    CONSTRAINT recovery_grants_used_state_check
        CHECK (state <> 'used' OR used_at IS NOT NULL)
);

CREATE INDEX recovery_grants_account_id_idx ON recovery_grants (account_id);

-- +goose Down
-- Откат не предусмотрен: миграции только вперёд.
SELECT 1;
