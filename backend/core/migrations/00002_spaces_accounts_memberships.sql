-- +goose Up
-- Пространство, аккаунт и членство: ядро доступа этапа 2.
--
-- Циклическая связь spaces.owner_membership_id → memberships.id решена в два
-- шага внутри этой же транзакционной миграции: сначала создаются таблицы,
-- затем добавляется составной внешний ключ владельца. Транзакция прикладного
-- уровня создаёт пространство с owner_membership_id = NULL, членство и только
-- затем выставляет указатель, поэтому целостность не требует отложенных
-- ограничений и не оставляет временных состояний после COMMIT.

CREATE TABLE spaces (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    state text NOT NULL,
    owner_membership_id uuid,
    created_at timestamptz NOT NULL DEFAULT now(),
    deletion_started_at timestamptz,
    purge_not_before timestamptz,
    purge_effective_at timestamptz,
    purge_started_at timestamptz,
    purged_at timestamptz,
    CONSTRAINT spaces_state_check
        CHECK (state IN ('active', 'pending_deletion', 'purging', 'purged')),
    CONSTRAINT spaces_purge_not_before_check
        CHECK (purge_not_before IS NULL OR deletion_started_at IS NOT NULL),
    CONSTRAINT spaces_purge_effective_check
        CHECK (purge_effective_at IS NULL OR purge_not_before IS NOT NULL),
    CONSTRAINT spaces_purge_timeline_check
        CHECK (
            (purge_not_before IS NULL OR purge_not_before >= deletion_started_at)
            AND (purge_effective_at IS NULL OR purge_effective_at >= purge_not_before)
            AND (purge_started_at IS NULL OR purge_started_at >= deletion_started_at)
            AND (purged_at IS NULL OR purge_started_at IS NULL OR purged_at >= purge_started_at)
        ),
    CONSTRAINT spaces_purged_at_check
        CHECK ((state = 'purged') = (purged_at IS NOT NULL)),
    CONSTRAINT spaces_purge_started_state_check
        CHECK (purge_started_at IS NULL OR state IN ('purging', 'purged')),
    CONSTRAINT spaces_purging_started_check
        CHECK (state <> 'purging' OR purge_started_at IS NOT NULL)
);

CREATE TABLE accounts (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    login text NOT NULL,
    display_name text NOT NULL,
    password_hash bytea NOT NULL,
    password_changed_at timestamptz NOT NULL,
    state text NOT NULL,
    purge_due_at timestamptz,
    created_at timestamptz NOT NULL DEFAULT now(),
    -- Логин хранится только в нижнем регистре: регистронезависимая
    -- уникальность обеспечивается этим CHECK вместе с UNIQUE (login).
    CONSTRAINT accounts_login_check
        CHECK (login ~ '^[a-z0-9._-]{3,64}$'),
    CONSTRAINT accounts_login_key UNIQUE (login),
    CONSTRAINT accounts_state_check
        CHECK (state IN ('active', 'pending_deletion')),
    CONSTRAINT accounts_password_hash_check
        CHECK (octet_length(password_hash) > 0),
    CONSTRAINT accounts_purge_due_at_check
        CHECK ((purge_due_at IS NULL) = (state = 'active')),
    CONSTRAINT accounts_purge_due_at_after_created_check
        CHECK (purge_due_at IS NULL OR purge_due_at >= created_at)
);

CREATE TABLE memberships (
    id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    space_id uuid NOT NULL REFERENCES spaces (id),
    account_id uuid NOT NULL REFERENCES accounts (id),
    slot smallint NOT NULL,
    state text NOT NULL,
    author_alias text NOT NULL,
    joined_at timestamptz NOT NULL DEFAULT now(),
    ended_at timestamptz,
    purge_due_at timestamptz,
    CONSTRAINT memberships_slot_check CHECK (slot IN (1, 2)),
    CONSTRAINT memberships_state_check CHECK (state IN ('active', 'ended')),
    CONSTRAINT memberships_author_alias_check CHECK (btrim(author_alias) <> ''),
    CONSTRAINT memberships_ended_at_check
        CHECK ((state = 'active') = (ended_at IS NULL)),
    CONSTRAINT memberships_purge_due_at_check
        CHECK ((state = 'active') = (purge_due_at IS NULL)),
    CONSTRAINT memberships_purge_due_timeline_check
        CHECK (purge_due_at IS NULL OR purge_due_at >= ended_at),
    -- Цель составного внешнего ключа владельца: членство и его пространство.
    CONSTRAINT memberships_id_space_id_key UNIQUE (id, space_id)
);

-- Не более одного действующего пространства. Индекс по константному
-- выражению допускает максимум одну строку среди состояний, отличных от
-- purged, и разрешает новую настройку после очистки.
CREATE UNIQUE INDEX spaces_one_active_key
    ON spaces ((true))
    WHERE state <> 'purged';

-- Не более двух активных членств: слот 1 или 2, повторное занятие слота
-- после выхода разрешено, потому что завершённые строки в индекс не входят.
CREATE UNIQUE INDEX memberships_space_slot_active_key
    ON memberships (space_id, slot)
    WHERE state = 'active';

-- Один активный членство на аккаунт.
CREATE UNIQUE INDEX memberships_account_active_key
    ON memberships (account_id)
    WHERE state = 'active';

CREATE INDEX memberships_space_id_idx ON memberships (space_id);
CREATE INDEX memberships_account_id_idx ON memberships (account_id);

-- Единственный владелец: указатель существует в одном экземпляре и обязан
-- ссылаться на членство того же пространства. Составной ключ (owner_membership_id,
-- id) → (memberships.id, memberships.space_id) запрещает чужое пространство и
-- отсутствующее членство. Состояние членства (active/ended) этим ключом не
-- проверяется и остаётся обязанностью транзакций передачи владения.
ALTER TABLE spaces
    ADD CONSTRAINT spaces_owner_membership_fk
    FOREIGN KEY (owner_membership_id, id)
    REFERENCES memberships (id, space_id);

-- +goose Down
-- Откат не предусмотрен: миграции только вперёд, схема исправляется новой
-- версией. Разрушающие Down-операции намеренно отсутствуют.
SELECT 1;
