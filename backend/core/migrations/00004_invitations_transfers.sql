-- +goose Up
-- Приглашения и передача владения.
--
-- Активность хранится в state, а не вычисляется через expires_at > now():
-- предикат частичного индекса не может зависеть от now(). Просроченное
-- приглашение переводится в expired планировщиком или проверкой активации,
-- поэтому частичный уникальный индекс (space_id) WHERE state = 'active' всегда
-- соответствует единственному действующему приглашению.

CREATE TABLE invitations (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id uuid NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    token_hash bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    used_at timestamptz,
    revoked_at timestamptz,
    state text NOT NULL,
    CONSTRAINT invitations_state_check
        CHECK (state IN ('active', 'used', 'revoked', 'expired')),
    CONSTRAINT invitations_token_hash_check CHECK (octet_length(token_hash) = 32),
    CONSTRAINT invitations_token_hash_key UNIQUE (token_hash),
    CONSTRAINT invitations_expiry_check CHECK (expires_at > created_at),
    CONSTRAINT invitations_state_timestamps_check
        CHECK (
            (state <> 'active'
                OR (used_at IS NULL AND revoked_at IS NULL))
            AND (state <> 'used'
                OR (used_at IS NOT NULL AND revoked_at IS NULL AND used_at >= created_at))
            AND (state <> 'revoked'
                OR (revoked_at IS NOT NULL AND used_at IS NULL AND revoked_at >= created_at))
            AND (state <> 'expired'
                OR (used_at IS NULL AND revoked_at IS NULL))
        )
);

CREATE UNIQUE INDEX invitations_space_active_key
    ON invitations (space_id)
    WHERE state = 'active';

CREATE INDEX invitations_space_id_idx ON invitations (space_id);

CREATE TABLE ownership_transfers (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id uuid NOT NULL REFERENCES spaces (id) ON DELETE CASCADE,
    from_membership_id uuid NOT NULL,
    to_membership_id uuid NOT NULL,
    initiated_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    confirmed_at timestamptz,
    state text NOT NULL,
    CONSTRAINT ownership_transfers_state_check
        CHECK (state IN ('pending', 'confirmed', 'cancelled', 'expired')),
    CONSTRAINT ownership_transfers_members_check
        CHECK (from_membership_id <> to_membership_id),
    CONSTRAINT ownership_transfers_expiry_check
        CHECK (expires_at > initiated_at),
    CONSTRAINT ownership_transfers_confirmed_check
        CHECK ((state = 'confirmed') = (confirmed_at IS NOT NULL)),
    CONSTRAINT ownership_transfers_confirmed_timeline_check
        CHECK (confirmed_at IS NULL OR confirmed_at >= initiated_at),
    -- Оба членства обязаны принадлежать пространству передачи. Составной ключ
    -- использует уникальность memberships (id, space_id).
    CONSTRAINT ownership_transfers_from_membership_fk
        FOREIGN KEY (from_membership_id, space_id)
        REFERENCES memberships (id, space_id) ON DELETE CASCADE,
    CONSTRAINT ownership_transfers_to_membership_fk
        FOREIGN KEY (to_membership_id, space_id)
        REFERENCES memberships (id, space_id) ON DELETE CASCADE
);

CREATE UNIQUE INDEX ownership_transfers_space_pending_key
    ON ownership_transfers (space_id)
    WHERE state = 'pending';

CREATE INDEX ownership_transfers_space_id_idx ON ownership_transfers (space_id);

-- +goose Down
-- Откат не предусмотрен: миграции только вперёд.
SELECT 1;
