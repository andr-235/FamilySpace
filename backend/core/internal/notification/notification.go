// Package notification хранит и читает внутриприложенческие уведомления.
//
// Email и внешние каналы не используются. Строка уведомления содержит только
// получателя, пространство, тип события и безопасный JSON-контекст: логин,
// имя, пароли, токены, коды, IP и user agent сюда не попадают. Факт прочтения
// не хранится, потому что продуктовая модель его не гарантирует.
package notification

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// KindOwnershipTransferRequested — участнику предложена передача владения.
	KindOwnershipTransferRequested = "ownership_transfer_requested"
	// KindOwnershipTransferConfirmed — передача завершена; роль изменена.
	KindOwnershipTransferConfirmed = "ownership_transfer_confirmed"
	// KindOwnershipTransferCancelled — передача отменена или отклонена.
	KindOwnershipTransferCancelled = "ownership_transfer_cancelled"
	// KindOwnershipTransferExpired — срок передачи истёк.
	KindOwnershipTransferExpired = "ownership_transfer_expired"
	// KindMembershipExcluded — участник исключён владельцем.
	KindMembershipExcluded = "membership_excluded"
	// KindSpaceDeletionStarted — владелец запустил удаление пространства.
	KindSpaceDeletionStarted = "space_deletion_started"
	// KindSpaceDeletionCancelled — удаление отменено до начала очистки.
	KindSpaceDeletionCancelled = "space_deletion_cancelled"

	// ListLimit ограничивает ответ GET /v1/notifications последними событиями.
	// Пагинация в этапе 2 не требуется.
	ListLimit = 100
)

// ErrUnavailable — отказ PostgreSQL без DSN и значений запроса.
var ErrUnavailable = errors.New("PostgreSQL недоступен")

// Notification — уведомление получателя. Payload остаётся JSON-объектом,
// записанным сервером; личные данные и секреты в него не помещаются.
type Notification struct {
	ID        string
	SpaceID   string
	Kind      string
	Payload   json.RawMessage
	CreatedAt time.Time
}

// Service читает уведомления аккаунта.
type Service struct {
	pool *pgxpool.Pool
}

// New создаёт сервис на существующем пуле соединений.
func New(pool *pgxpool.Pool) *Service {
	return &Service{pool: pool}
}

// List возвращает последние уведомления аккаунта. Пустой результат — пустой
// срез, а не nil: ответ API всегда содержит JSON-массив.
func (s *Service) List(ctx context.Context, accountID string) ([]Notification, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, coalesce(space_id::text, ''), kind, payload, created_at
		FROM notifications
		WHERE account_id = $1
		ORDER BY created_at DESC, id DESC
		LIMIT $2`,
		accountID, ListLimit,
	)
	if err != nil {
		return nil, unavailable(err)
	}
	defer rows.Close()

	items := make([]Notification, 0, 8)
	for rows.Next() {
		var item Notification
		if err := rows.Scan(&item.ID, &item.SpaceID, &item.Kind, &item.Payload, &item.CreatedAt); err != nil {
			return nil, unavailable(err)
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, unavailable(err)
	}
	return items, nil
}

// Execer — минимальная часть транзакции, нужная для записи уведомления в
// транзакции вызывающей стороны. Уведомление фиксируется вместе с событием,
// а не отдельным запросом после COMMIT.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// Insert записывает уведомление в открытой транзакции. spaceID может быть
// пустым. payload сериализуется как JSON-объект; значения должны быть
// скалярными и не содержать персональных данных.
func Insert(ctx context.Context, db Execer, accountID, spaceID, kind string,
	payload map[string]any, at time.Time,
) error {
	raw, err := payloadJSON(payload)
	if err != nil {
		return err
	}

	var space any
	if spaceID != "" {
		space = spaceID
	}
	_, err = db.Exec(ctx, `
		INSERT INTO notifications (account_id, space_id, kind, payload, created_at)
		VALUES ($1, $2, $3, $4::jsonb, $5)`,
		accountID, space, kind, raw, at.UTC(),
	)
	if err != nil {
		return unavailable(err)
	}
	return nil
}

func payloadJSON(payload map[string]any) ([]byte, error) {
	if payload == nil {
		payload = map[string]any{}
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, errors.New("контекст уведомления не сериализуется")
	}
	return raw, nil
}

func unavailable(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%w: код %s", ErrUnavailable, pgErr.Code)
	}
	return ErrUnavailable
}

// Убедимся, что pgx.Tx удовлетворяет Execer: уведомление всегда пишется в
// транзакции вызывающего события.
var _ Execer = (pgx.Tx)(nil)
