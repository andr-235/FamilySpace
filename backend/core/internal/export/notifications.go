package export

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/andr-235/familyspace/core/internal/notification"
)

// notificationPayloadPolicy задаёт единственные поля, которые попадают из
// notifications.payload в экспорт. Политика привязана к типу уведомления и
// проверяет значение, а не только имя поля: новый небезопасный payload,
// записанный в обход контракта notification.Insert, не станет утечкой.
//
// Поле, которого нет в политике, не экспортируется. Незнакомый тип
// уведомления экспортируется с пустым payload. Это осознанно жёсткое правило:
// добавление безопасного поля требует явного изменения политики и теста.
var notificationPayloadPolicy = map[string]map[string]func(string) bool{
	notification.KindOwnershipTransferRequested: {
		"expires_at": validTimestamp,
	},
	notification.KindOwnershipTransferConfirmed: {
		"role": enum("owner", "member"),
	},
	notification.KindOwnershipTransferCancelled: {
		"reason": enum(
			"cancelled",
			"expired",
			"password_change",
			"recovery_code",
			"recovery_password",
		),
	},
	notification.KindOwnershipTransferExpired: {
		"reason": enum("expired"),
	},
	notification.KindMembershipExcluded: {
		"reason":       enum("left", "excluded"),
		"access":       enum("export_only"),
		"purge_due_at": validTimestamp,
	},
	notification.KindSpaceDeletionStarted: {
		"purge_effective_at": validTimestamp,
	},
	notification.KindSpaceDeletionCancelled: {
		"reason": enum("cancelled"),
	},
}

// safeNotificationPayload возвращает JSON-объект только с разрешёнными полями
// типа уведомления. Значения обязаны быть строками: вложенные объекты и
// массивы не экспортируются даже в разрешённом поле.
func safeNotificationPayload(kind string, raw json.RawMessage) json.RawMessage {
	policy, ok := notificationPayloadPolicy[kind]
	if !ok || len(raw) == 0 {
		return json.RawMessage("{}")
	}

	var input map[string]json.RawMessage
	if err := json.Unmarshal(raw, &input); err != nil || input == nil {
		return json.RawMessage("{}")
	}

	safe := make(map[string]string, len(policy))
	for field, allowed := range policy {
		value, exists := input[field]
		if !exists {
			continue
		}
		var text string
		if err := json.Unmarshal(value, &text); err != nil {
			continue
		}
		if !allowed(text) {
			continue
		}
		safe[field] = text
	}

	encoded, err := json.Marshal(safe)
	if err != nil {
		return json.RawMessage("{}")
	}
	return encoded
}

// enum разрешает короткое стабильное значение из закрытого списка.
func enum(values ...string) func(string) bool {
	allowed := make(map[string]struct{}, len(values))
	for _, value := range values {
		allowed[value] = struct{}{}
	}
	return func(value string) bool {
		if len(value) == 0 || len(value) > 64 {
			return false
		}
		_, ok := allowed[value]
		return ok
	}
}

// validTimestamp принимает RFC 3339 в UTC с суффиксом Z: формат экспорта не
// зависит от часового пояса сервера и совпадает с остальными датами архива.
func validTimestamp(value string) bool {
	if len(value) == 0 || len(value) > 40 || !strings.HasSuffix(value, "Z") {
		return false
	}
	_, err := time.Parse(time.RFC3339Nano, value)
	return err == nil
}
