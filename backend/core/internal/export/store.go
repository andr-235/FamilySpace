package export

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	// snapshotNotificationLimit ограничивает число уведомлений, читаемых в
	// память для одного архива. В этапе 2 уведомления — редкие одноразовые
	// события; 1000 строк с большим запасом покрывает нормальную историю, а
	// превышение считается аномалией, а не поводом молча обрезать экспорт.
	snapshotNotificationLimit = 1000
	// snapshotNotificationBytes ограничивает суммарный размер payload,
	// прочитанного до проверки размера архива. Позволяет отказать до
	// выделения памяти под аномально большой JSON.
	snapshotNotificationBytes = 8 << 20
)

// loadSnapshot читает данные аккаунта, его текущее или последнее членство,
// состояние пространства и собственные уведомления. Запросы не блокируют
// строки: экспорт фиксирует состояние на момент чтения, а срок хранения
// артефакта вычисляется из этого состояния и проверяется при погашении токена.
func (s *Service) loadSnapshot(ctx context.Context, accountID string) (snapshot, error) {
	var (
		value snapshot

		accountPurgeAt time.Time
		accountPurge   bool

		membershipID        string
		membershipSpaceID   string
		membershipSlot      int
		membershipState     string
		membershipAlias     string
		membershipJoinedAt  time.Time
		membershipEndedAt   time.Time
		membershipEnded     bool
		membershipPurgeAt   time.Time
		membershipPurge     bool
		spaceState          string
		spacePurgeEffective time.Time
		spaceEffectiveSet   bool
		spacePurgeNotBefore time.Time
		spaceNotBeforeSet   bool
	)

	err := s.pool.QueryRow(ctx, `
		SELECT a.id::text, a.login, a.display_name, a.state, a.created_at,
		       coalesce(a.purge_due_at, to_timestamp(0)), a.purge_due_at IS NOT NULL,
		       coalesce(m.id::text, ''), coalesce(m.space_id::text, ''),
		       coalesce(m.slot, 0), coalesce(m.state, ''), coalesce(m.author_alias, ''),
		       coalesce(m.joined_at, to_timestamp(0)),
		       coalesce(m.ended_at, to_timestamp(0)), m.ended_at IS NOT NULL,
		       coalesce(m.purge_due_at, to_timestamp(0)), m.purge_due_at IS NOT NULL,
		       coalesce(s.state, ''),
		       coalesce(s.purge_effective_at, to_timestamp(0)),
		       s.purge_effective_at IS NOT NULL,
		       coalesce(s.purge_not_before, to_timestamp(0)),
		       s.purge_not_before IS NOT NULL
		FROM accounts a
		LEFT JOIN LATERAL (
			SELECT id, space_id, slot, state, author_alias, joined_at, ended_at, purge_due_at
			FROM memberships
			WHERE account_id = a.id
			ORDER BY (state = 'active') DESC, joined_at DESC, id DESC
			LIMIT 1
		) m ON true
		LEFT JOIN spaces s ON s.id = m.space_id
		WHERE a.id = $1`,
		accountID,
	).Scan(
		&value.Account.ID, &value.Account.Login, &value.Account.DisplayName,
		&value.Account.State, &value.Account.CreatedAt,
		&accountPurgeAt, &accountPurge,
		&membershipID, &membershipSpaceID,
		&membershipSlot, &membershipState, &membershipAlias,
		&membershipJoinedAt,
		&membershipEndedAt, &membershipEnded,
		&membershipPurgeAt, &membershipPurge,
		&spaceState,
		&spacePurgeEffective, &spaceEffectiveSet,
		&spacePurgeNotBefore, &spaceNotBeforeSet,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return snapshot{}, ErrUnauthenticated
	}
	if err != nil {
		return snapshot{}, dbUnavailable(err)
	}

	value.Account.PurgeDueAt = timePointer(accountPurgeAt, accountPurge)
	if membershipID != "" {
		value.Membership = &membershipSnapshot{
			SpaceID:     membershipSpaceID,
			Slot:        membershipSlot,
			State:       membershipState,
			AuthorAlias: membershipAlias,
			JoinedAt:    membershipJoinedAt,
			EndedAt:     timePointer(membershipEndedAt, membershipEnded),
			PurgeDueAt:  timePointer(membershipPurgeAt, membershipPurge),
		}
		if membershipSpaceID != "" {
			value.Space = &spaceSnapshot{
				State:            spaceState,
				PurgeEffectiveAt: timePointer(spacePurgeEffective, spaceEffectiveSet),
				PurgeNotBefore:   timePointer(spacePurgeNotBefore, spaceNotBeforeSet),
			}
		}
	}

	var notificationCount int
	var notificationBytes int64
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*), coalesce(sum(octet_length(payload::text)), 0)
		FROM notifications
		WHERE account_id = $1`,
		accountID,
	).Scan(&notificationCount, &notificationBytes); err != nil {
		return snapshot{}, dbUnavailable(err)
	}
	if notificationCount > snapshotNotificationLimit || notificationBytes > snapshotNotificationBytes {
		return snapshot{}, ErrTooLarge
	}

	rows, err := s.pool.Query(ctx, `
		SELECT kind, payload, created_at
		FROM notifications
		WHERE account_id = $1
		ORDER BY created_at, id
		LIMIT $2`,
		accountID, snapshotNotificationLimit+1,
	)
	if err != nil {
		return snapshot{}, dbUnavailable(err)
	}
	defer rows.Close()

	loadedBytes := int64(0)
	value.Notifications = make([]notificationSnapshot, 0, 8)
	for rows.Next() {
		var item notificationSnapshot
		if err := rows.Scan(&item.Kind, &item.Payload, &item.CreatedAt); err != nil {
			return snapshot{}, dbUnavailable(err)
		}
		value.Notifications = append(value.Notifications, item)
		loadedBytes += int64(len(item.Payload))
		if len(value.Notifications) > snapshotNotificationLimit || loadedBytes > snapshotNotificationBytes {
			return snapshot{}, ErrTooLarge
		}
	}
	if err := rows.Err(); err != nil {
		return snapshot{}, dbUnavailable(err)
	}
	return value, nil
}

func timePointer(value time.Time, present bool) *time.Time {
	if !present {
		return nil
	}
	utc := value.UTC()
	return &utc
}
