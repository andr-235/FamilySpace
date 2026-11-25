package invitation

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/password"
	"github.com/andr-235/familyspace/core/internal/recovery"
)

const (
	spaceStateActive = "active"
	membershipActive = "active"
	invitationActive = "active"
	invitationUsed   = "used"
	invitationRevoke = "revoked"
	invitationExpire = "expired"
)

// Service выполняет операции приглашений против PostgreSQL.
type Service struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// New создаёт сервис с системными часами.
func New(pool *pgxpool.Pool) *Service {
	return NewWithClock(pool, time.Now)
}

// NewWithClock создаёт сервис с заданными часами: срок 48 часов и граница
// просрочки проверяются контролируемо, без реального ожидания.
func NewWithClock(pool *pgxpool.Pool, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{pool: pool, now: now}
}

// Now возвращает текущее время сервиса в UTC.
func (s *Service) Now() time.Time {
	return s.now().UTC()
}

// Create выпускает новое приглашение. В одной транзакции блокируется строка
// пространства, повторно проверяются владелец, состояние пространства,
// отсутствие незавершённой передачи и свободный слот, затем прежнее активное
// приглашение переводится в revoked или expired и создаётся новое.
//
// Блокировка пространства сериализует конкурентные выпуски: два активных
// токена на пространство не остаются.
func (s *Service) Create(ctx context.Context, actor Actor) (Created, error) {
	now := s.Now()

	token, err := newToken()
	if err != nil {
		return Created{}, err
	}
	tokenHash, ok := HashToken(token)
	if !ok {
		return Created{}, errors.New("не удалось сформировать токен приглашения")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Created{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	spaceState, err := lockOwnedSpace(ctx, tx, actor, now)
	if err != nil {
		return Created{}, err
	}
	if spaceState != spaceStateActive {
		return Created{}, ErrSpaceNotActive
	}

	if err := requireFreeSlot(ctx, tx, actor.SpaceID); err != nil {
		return Created{}, err
	}

	expiresAt := now.Add(TTL)

	if err := expireStale(ctx, tx, actor.SpaceID, now); err != nil {
		return Created{}, err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE invitations
		SET state = $2, revoked_at = $3
		WHERE space_id = $1 AND state = $4`,
		actor.SpaceID, invitationRevoke, now, invitationActive,
	); err != nil {
		return Created{}, unavailable(err)
	}

	var created Created
	err = tx.QueryRow(ctx, `
		INSERT INTO invitations (space_id, token_hash, created_at, expires_at, state)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id`,
		actor.SpaceID, tokenHash, now, expiresAt, invitationActive,
	).Scan(&created.ID)
	if err != nil {
		return Created{}, unavailable(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return Created{}, unavailable(err)
	}

	created.Token = token
	created.CreatedAt = now
	created.ExpiresAt = expiresAt
	return created, nil
}

// RevokeCurrent отзывает действующее приглашение пространства. Повторный
// вызов безопасен: отсутствие активного приглашения не является ошибкой.
// Использованные приглашения и созданные членства не затрагиваются.
func (s *Service) RevokeCurrent(ctx context.Context, actor Actor) (bool, error) {
	now := s.Now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	spaceState, err := lockOwnedSpace(ctx, tx, actor, now)
	if err != nil {
		return false, err
	}
	if spaceState != spaceStateActive {
		return false, ErrSpaceNotActive
	}

	if err := expireStale(ctx, tx, actor.SpaceID, now); err != nil {
		return false, err
	}
	tag, err := tx.Exec(ctx, `
		UPDATE invitations
		SET state = $2, revoked_at = $3
		WHERE space_id = $1 AND state = $4`,
		actor.SpaceID, invitationRevoke, now, invitationActive,
	)
	if err != nil {
		return false, unavailable(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, unavailable(err)
	}
	return tag.RowsAffected() > 0, nil
}

// Activate атомарно создаёт аккаунт приглашённого, активное членство слота 2 и
// погашает приглашение. Порядок блокировок — пространство, затем приглашение —
// совпадает с выпуском и отзывом и исключает взаимную блокировку.
//
// Неверный, использованный, отозванный и просроченный токен дают один и тот же
// ErrInvitationInvalid без частичных строк. Сессия участника создаётся
// вызывающим кодом после COMMIT.
func (s *Service) Activate(ctx context.Context, input Activation) (Activated, error) {
	now := s.Now()

	spaceID, err := s.lookupInvitation(ctx, input.TokenHash, now)
	if errors.Is(err, pgx.ErrNoRows) {
		// Просроченная строка ещё хранится как active: переводим её в expired,
		// чтобы частичный уникальный индекс не мешал выпуску нового
		// приглашения. Погашение не создаёт аккаунт и не меняет членства.
		_, _ = s.pool.Exec(ctx, `
			UPDATE invitations
			SET state = $2
			WHERE token_hash = $1 AND state = $3 AND expires_at <= $4`,
			input.TokenHash, invitationExpire, invitationActive, now)
		return Activated{}, ErrInvitationInvalid
	}
	if err != nil {
		return Activated{}, err
	}

	hash, err := password.Hash(input.Password)
	if err != nil {
		return Activated{}, err
	}

	// Набор резервных кодов создаётся до транзакции: ошибка источника
	// случайности не оставляет ни аккаунта, ни членства.
	codes, err := recovery.GenerateSet()
	if err != nil {
		return Activated{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Activated{}, unavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// 1. Строка пространства блокируется первой — тот же порядок, что у
	// выпуска и отзыва приглашения.
	var spaceState string
	err = tx.QueryRow(ctx, `
		SELECT state FROM spaces WHERE id = $1 FOR NO KEY UPDATE`, spaceID,
	).Scan(&spaceState)
	if errors.Is(err, pgx.ErrNoRows) {
		return Activated{}, ErrInvitationInvalid
	}
	if err != nil {
		return Activated{}, unavailable(err)
	}
	if spaceState != spaceStateActive {
		return Activated{}, ErrSpaceNotActive
	}

	// 2. Приглашение блокируется и повторно проверяется после ожидания.
	var (
		invitationID string
		state        string
		expiresAt    time.Time
	)
	err = tx.QueryRow(ctx, `
		SELECT id, state, expires_at
		FROM invitations
		WHERE token_hash = $1 AND space_id = $2
		FOR UPDATE`,
		input.TokenHash, spaceID,
	).Scan(&invitationID, &state, &expiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Activated{}, ErrInvitationInvalid
	}
	if err != nil {
		return Activated{}, unavailable(err)
	}
	if state != invitationActive {
		return Activated{}, ErrInvitationInvalid
	}
	if !now.Before(expiresAt) {
		if _, err := tx.Exec(ctx, `
			UPDATE invitations SET state = $2
			WHERE id = $1 AND state = $3`,
			invitationID, invitationExpire, invitationActive,
		); err != nil {
			return Activated{}, unavailable(err)
		}
		if err := tx.Commit(ctx); err != nil {
			return Activated{}, unavailable(err)
		}
		return Activated{}, ErrInvitationInvalid
	}

	// 3. Незавершённая передача владения запрещает изменение состава.
	if err := requireNoPendingTransfer(ctx, tx, spaceID, now); err != nil {
		return Activated{}, err
	}

	// 4. Свободный слот 2 проверяется до вставки; частичный уникальный индекс
	// остаётся резервной защитой от гонки.
	if err := requireFreeSlot(ctx, tx, spaceID); err != nil {
		return Activated{}, err
	}

	// 5. Аккаунт создаётся в той же транзакции: отказ членства ниже откатит и
	// его, и погашение приглашения.
	var accountID string
	err = tx.QueryRow(ctx, `
		INSERT INTO accounts (login, display_name, password_hash, password_changed_at, state)
		VALUES ($1, $2, $3, $4, 'active')
		RETURNING id`,
		input.Login, input.DisplayName, hash, now,
	).Scan(&accountID)
	if err != nil {
		return Activated{}, classifyAccountError(err)
	}

	alias, err := nextAuthorAlias(ctx, tx, spaceID)
	if err != nil {
		return Activated{}, err
	}

	var membershipID string
	err = tx.QueryRow(ctx, `
		INSERT INTO memberships (space_id, account_id, slot, state, author_alias, joined_at)
		VALUES ($1, $2, 2, 'active', $3, $4)
		RETURNING id`,
		spaceID, accountID, alias, now,
	).Scan(&membershipID)
	if err != nil {
		return Activated{}, classifyMembershipError(err)
	}

	// 6. Набор резервных кодов записывается в ту же транзакцию: отказ любого
	// INSERT откатывает аккаунт, членство и погашение приглашения.
	if err := recovery.InsertCodes(ctx, tx, accountID, codes); err != nil {
		return Activated{}, err
	}

	tag, err := tx.Exec(ctx, `
		UPDATE invitations
		SET state = $2, used_at = $3
		WHERE id = $1 AND state = $4`,
		invitationID, invitationUsed, now, invitationActive,
	)
	if err != nil {
		return Activated{}, unavailable(err)
	}
	if tag.RowsAffected() != 1 {
		return Activated{}, ErrInvitationInvalid
	}

	if err := tx.Commit(ctx); err != nil {
		return Activated{}, unavailable(err)
	}

	return Activated{
		AccountID:     accountID,
		MembershipID:  membershipID,
		SpaceID:       spaceID,
		Login:         input.Login,
		DisplayName:   input.DisplayName,
		AuthorAlias:   alias,
		JoinedAt:      now,
		RecoveryCodes: codes,
	}, nil
}

// Current возвращает действующее приглашение пространства без создания,
// продления или изменения строки. Просроченное приглашение не считается
// действующим даже до ленивой смены состояния. Роль проверяется по
// spaces.owner_membership_id и активному членству.
func (s *Service) Current(ctx context.Context, actor Actor) (*Current, error) {
	now := s.Now()

	var spaceState string
	err := s.pool.QueryRow(ctx, `
		SELECT sp.state
		FROM spaces sp
		JOIN memberships m
		  ON m.space_id = sp.id
		 AND m.id = $1
		 AND m.account_id = $2
		 AND m.state = 'active'
		JOIN accounts a ON a.id = m.account_id AND a.state = 'active'
		WHERE sp.id = $3 AND sp.owner_membership_id = m.id`,
		actor.MembershipID, actor.AccountID, actor.SpaceID,
	).Scan(&spaceState)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotOwner
	}
	if err != nil {
		return nil, unavailable(err)
	}
	if spaceState != spaceStateActive {
		return nil, ErrSpaceNotActive
	}

	var current Current
	err = s.pool.QueryRow(ctx, `
		SELECT state, created_at, expires_at
		FROM invitations
		WHERE space_id = $1 AND state = 'active' AND expires_at > $2
		ORDER BY created_at DESC
		LIMIT 1`,
		actor.SpaceID, now,
	).Scan(&current.Status, &current.CreatedAt, &current.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, unavailable(err)
	}
	return &current, nil
}

// lookupInvitation находит действующее приглашение по хешу токена до
// хеширования пароля. Тяжёлый Argon2id не выполняется для заведомо
// недействительного токена.
func (s *Service) lookupInvitation(ctx context.Context, tokenHash []byte, now time.Time) (string, error) {
	var spaceID string
	err := s.pool.QueryRow(ctx, `
		SELECT space_id::text
		FROM invitations
		WHERE token_hash = $1 AND state = $2 AND expires_at > $3`,
		tokenHash, invitationActive, now,
	).Scan(&spaceID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", pgx.ErrNoRows
		}
		return "", unavailable(err)
	}
	return spaceID, nil
}

// lockOwnedSpace блокирует пространство и проверяет по PostgreSQL, что актор —
// действующий владелец с активным аккаунтом и активным членством. Роль не
// выводится из slot: источник истины — spaces.owner_membership_id. Режим
// NO KEY UPDATE совместим с KEY SHARE внешнего ключа notifications.space_id.
func lockOwnedSpace(ctx context.Context, tx pgx.Tx, actor Actor, now time.Time) (string, error) {
	var (
		state             string
		ownerMembershipID string
	)
	err := tx.QueryRow(ctx, `
		SELECT state, coalesce(owner_membership_id::text, '')
		FROM spaces
		WHERE id = $1
		FOR NO KEY UPDATE`,
		actor.SpaceID,
	).Scan(&state, &ownerMembershipID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotOwner
	}
	if err != nil {
		return "", unavailable(err)
	}

	var membershipSpaceID, membershipAccountID, membershipState string
	err = tx.QueryRow(ctx, `
		SELECT space_id::text, account_id::text, state
		FROM memberships
		WHERE id = $1 AND space_id = $2
		FOR SHARE`,
		actor.MembershipID, actor.SpaceID,
	).Scan(&membershipSpaceID, &membershipAccountID, &membershipState)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotOwner
	}
	if err != nil {
		return "", unavailable(err)
	}
	if membershipState != membershipActive || membershipAccountID != actor.AccountID ||
		membershipSpaceID != actor.SpaceID || ownerMembershipID != actor.MembershipID {
		return "", ErrNotOwner
	}

	var accountState string
	err = tx.QueryRow(ctx, `SELECT state FROM accounts WHERE id = $1`, actor.AccountID).Scan(&accountState)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotOwner
	}
	if err != nil {
		return "", unavailable(err)
	}
	if accountState != "active" {
		return "", ErrNotOwner
	}

	if err := requireNoPendingTransfer(ctx, tx, actor.SpaceID, now); err != nil {
		return "", err
	}
	return state, nil
}

// requireNoPendingTransfer запрещает изменение состава, пока передача
// действительно активна. Просроченная строка не блокирует операцию: запрет
// временный, даже если передачу ещё не перевели в expired отдельным вызовом.
func requireNoPendingTransfer(ctx context.Context, tx pgx.Tx, spaceID string, now time.Time) error {
	var pending bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM ownership_transfers
			WHERE space_id = $1 AND state = 'pending' AND expires_at > $2
		)`,
		spaceID, now,
	).Scan(&pending); err != nil {
		return unavailable(err)
	}
	if pending {
		return ErrCompositionLocked
	}
	return nil
}

func requireFreeSlot(ctx context.Context, tx pgx.Tx, spaceID string) error {
	var active int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM memberships
		WHERE space_id = $1 AND state = 'active'`,
		spaceID,
	).Scan(&active); err != nil {
		return unavailable(err)
	}
	if active >= 2 {
		return ErrSpaceFull
	}
	return nil
}

func expireStale(ctx context.Context, tx pgx.Tx, spaceID string, now time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE invitations SET state = $2
		WHERE space_id = $1 AND state = $3 AND expires_at <= $4`,
		spaceID, invitationExpire, invitationActive, now)
	if err != nil {
		return unavailable(err)
	}
	return nil
}

// nextAuthorAlias выдаёт неличную подпись из монотонного счётчика пространства:
// «Участник 2» при первом приглашённом, «Участник 3» после выхода прежнего и
// нового приглашения. Счётчик хранится в spaces и переживает удаление строк
// членств, поэтому номер не повторяется. Логин, имя и идентификаторы в подпись
// не входят.
func nextAuthorAlias(ctx context.Context, tx pgx.Tx, spaceID string) (string, error) {
	var number int
	if err := tx.QueryRow(ctx, `
		UPDATE spaces
		SET author_alias_seq = author_alias_seq + 1
		WHERE id = $1
		RETURNING author_alias_seq`,
		spaceID,
	).Scan(&number); err != nil {
		return "", unavailable(err)
	}
	return fmt.Sprintf("Участник %d", number), nil
}

func classifyAccountError(err error) error {
	if constraint, ok := uniqueViolationConstraint(err); ok && constraint == "accounts_login_key" {
		return ErrLoginUnavailable
	}
	return unavailable(err)
}

func classifyMembershipError(err error) error {
	if constraint, ok := uniqueViolationConstraint(err); ok {
		switch constraint {
		case "memberships_space_slot_active_key":
			return ErrSpaceFull
		case "memberships_account_active_key":
			return ErrSpaceFull
		}
	}
	return unavailable(err)
}

func uniqueViolationConstraint(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName, true
	}
	return "", false
}

func unavailable(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%w: код %s", ErrUnavailable, pgErr.Code)
	}
	return ErrUnavailable
}
