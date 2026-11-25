// Package membership завершает членство участника семейного пространства.
//
// Добровольный выход разрешён только обычному активному участнику, исключение —
// только текущему владельцу для другого активного участника. Владелец не может
// выйти, пока владеет пространством. Завершение членства освобождает слот,
// отзывает сессии и переводит аккаунт в pending_deletion ровно на 720 часов.
package membership

import (
	"errors"
	"time"
)

const (
	// RetentionPeriod — срок хранения личных данных аккаунта: 720 часов.
	RetentionPeriod = 720 * time.Hour

	spaceStateActive          = "active"
	spaceStatePendingDeletion = "pending_deletion"
	membershipActive          = "active"
	accountActive             = "active"
)

var (
	// ErrNotActiveMember — аккаунт не имеет активного членства в пространстве.
	ErrNotActiveMember = errors.New("действие доступно только активному участнику")
	// ErrOwnerCannotLeave — текущий владелец не может выйти без передачи роли
	// или удаления пространства.
	ErrOwnerCannotLeave = errors.New("владелец не может выйти без передачи владения")
	// ErrNotOwner — исключение доступно только текущему владельцу.
	ErrNotOwner = errors.New("действие доступно только текущему владельцу")
	// ErrMemberNotFound — членство не существует или принадлежит другому
	// пространству. Наружу это неотличимо от отсутствия объекта.
	ErrMemberNotFound = errors.New("участник не найден")
	// ErrCannotRemoveOwner — исключить владельца или самого себя нельзя.
	ErrCannotRemoveOwner = errors.New("владельца нельзя исключить")
	// ErrMemberNotActive — целевое членство или аккаунт не позволяют завершение.
	ErrMemberNotActive = errors.New("участник неактивен")
	// ErrSpaceNotActive — пространство не находится в состоянии active.
	ErrSpaceNotActive = errors.New("пространство неактивно")
	// ErrCompositionLocked — незавершённая передача владения блокирует
	// изменение состава.
	ErrCompositionLocked = errors.New("изменение состава приостановлено")
	// ErrUnavailable — отказ PostgreSQL без DSN и значений запроса.
	ErrUnavailable = errors.New("PostgreSQL недоступен")
)

// Actor — проверенная сессия и её членство.
type Actor struct {
	AccountID    string
	MembershipID string
	SpaceID      string
}

// Result — завершённое или уже завершённое членство.
type Result struct {
	MembershipID string
	AccountID    string
	EndedAt      time.Time
	PurgeDueAt   time.Time
	AlreadyEnded bool
}

// Member — действующее членство в пространстве без личных данных аккаунта.
// Логин, account_id и служебные поля наружу не выдаются.
type Member struct {
	MembershipID string
	DisplayName  string
	Role         string
}

// EndTimes возвращает единое время события и срок очистки: ended_at и ровно
// ended_at + 720 часов. Оба значения — UTC с точностью PostgreSQL.
func EndTimes(now time.Time) (endedAt, purgeDueAt time.Time) {
	endedAt = now.UTC().Truncate(time.Microsecond)
	return endedAt, endedAt.Add(RetentionPeriod)
}
