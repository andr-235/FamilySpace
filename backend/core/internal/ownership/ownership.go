// Package ownership реализует передачу владения семейным пространством.
//
// Передача требует согласия обеих сторон: владелец инициирует её с повторной
// проверкой пароля, целевой участник подтверждает своим паролем в течение
// 24 часов. Роли меняются атомарно через spaces.owner_membership_id, сессии
// обоих аккаунтов отзываются, поэтому новый владелец получает права только
// после нового входа. Номер слота в определении роли не участвует.
package ownership

import (
	"errors"
	"time"
)

const (
	// TTL — срок подтверждения передачи: ровно 24 часа.
	TTL = 24 * time.Hour

	spaceStateActive = "active"
	membershipActive = "active"
	accountActive    = "active"

	transferPending   = "pending"
	transferConfirmed = "confirmed"
	transferCancelled = "cancelled"
	transferExpired   = "expired"
)

var (
	// ErrNotOwner — инициатор не является текущим владельцем по
	// spaces.owner_membership_id или его членство/аккаунт неактивны.
	ErrNotOwner = errors.New("действие доступно только текущему владельцу")
	// ErrNotTarget — подтверждение или отклонение выполняет не тот участник.
	ErrNotTarget = errors.New("действие доступно только целевому участнику")
	// ErrNotParticipant — отмена доступна только стороне передачи.
	ErrNotParticipant = errors.New("действие доступно только стороне передачи")
	// ErrInvalidPassword — повторное подтверждение пароля не удалось.
	ErrInvalidPassword = errors.New("неверный пароль")
	// ErrSpaceNotActive — пространство не находится в состоянии active.
	ErrSpaceNotActive = errors.New("пространство неактивно")
	// ErrTransferPending — на пространстве уже есть незавершённая передача.
	ErrTransferPending = errors.New("передача владения уже инициирована")
	// ErrTransferNotPending — незавершённой передачи нет или она уже завершена.
	ErrTransferNotPending = errors.New("незавершённая передача отсутствует")
	// ErrTransferExpired — срок 24 часа истёк.
	ErrTransferExpired = errors.New("срок передачи владения истёк")
	// ErrTransferConflict — состояние владельца или членств изменилось.
	ErrTransferConflict = errors.New("состояние передачи изменилось")
	// ErrNoTarget — в пространстве нет второго активного участника.
	ErrNoTarget = errors.New("в пространстве нет второго активного участника")
	// ErrUnavailable — отказ PostgreSQL без DSN и значений запроса.
	ErrUnavailable = errors.New("PostgreSQL недоступен")
)

// Actor — проверенная сессия и её членство. Роль повторно проверяется по
// PostgreSQL внутри транзакции, а не берётся из запроса клиента.
type Actor struct {
	AccountID    string
	MembershipID string
	SpaceID      string
}

// Transfer — параметры созданной или подтверждённой передачи.
type Transfer struct {
	ID               string
	FromMembershipID string
	ToMembershipID   string
	InitiatedAt      time.Time
	ExpiresAt        time.Time
}

// Current — действующая передача без идентификаторов участников.
type Current struct {
	Status      string
	RequestedAt time.Time
	ExpiresAt   time.Time
}

// CancelOutcome — результат DELETE /v1/ownership-transfer.
type CancelOutcome string

const (
	// CancelCancelled — незавершённая передача отменена или отклонена.
	CancelCancelled CancelOutcome = "cancelled"
	// CancelExpired — передача уже истекла и переведена в expired.
	CancelExpired CancelOutcome = "expired"
	// CancelNone — незавершённой передачи не было.
	CancelNone CancelOutcome = "none"
)

// Expiry возвращает момент истечения передачи от указанного времени.
// Функция отделена, чтобы ровно 24 часа проверялись unit-тестом.
func Expiry(now time.Time) time.Time {
	return now.UTC().Truncate(time.Microsecond).Add(TTL)
}
