package accountpurge

import (
	"errors"
	"strings"
	"testing"
	"time"
)

const testAccountID = "11111111-1111-1111-1111-111111111111"

func TestOptionsNormalized(t *testing.T) {
	defaults := DefaultOptions()

	got := Options{}.normalized()
	if got != defaults {
		t.Fatalf("нулевые пределы = %+v, ожидались значения по умолчанию %+v", got, defaults)
	}

	got = Options{Interval: time.Minute, ObjectPrefix: "tenant"}.normalized()
	if got.Interval != time.Minute {
		t.Fatalf("Interval = %s, ожидалась 1m", got.Interval)
	}
	if got.ObjectPrefix != "tenant/" {
		t.Fatalf("ObjectPrefix = %q, ожидался tenant/", got.ObjectPrefix)
	}
	if got.PassTimeout != defaults.PassTimeout || got.S3OperationTimeout != defaults.S3OperationTimeout ||
		got.BatchSize != defaults.BatchSize {
		t.Fatalf("незаданные пределы не заменены значениями по умолчанию: %+v", got)
	}
}

func TestValidObjectKey(t *testing.T) {
	other := "22222222-2222-2222-2222-222222222222"
	tests := []struct {
		name      string
		key       string
		prefix    string
		accountID string
		want      bool
	}{
		{name: "свой объект", key: "exports/" + testAccountID + "/artifact.zip", prefix: "exports/", accountID: testAccountID, want: true},
		{name: "вложенный путь", key: "exports/" + testAccountID + "/parts/1.zip", prefix: "exports/", accountID: testAccountID, want: true},
		{name: "тестовый префикс", key: "exports/fs_it-abc/" + testAccountID + "/x", prefix: "exports/fs_it-abc/", accountID: testAccountID, want: true},
		{name: "чужой аккаунт", key: "exports/" + other + "/artifact.zip", prefix: "exports/", accountID: testAccountID},
		{name: "чужой корневой префикс", key: "media/" + testAccountID + "/x", prefix: "exports/", accountID: testAccountID},
		{name: "пустой ключ", key: "", prefix: "exports/", accountID: testAccountID},
		{name: "только аккаунт", key: "exports/" + testAccountID, prefix: "exports/", accountID: testAccountID},
		{name: "пустое имя", key: "exports/" + testAccountID + "/", prefix: "exports/", accountID: testAccountID},
		{name: "выход вверх", key: "exports/" + testAccountID + "/../x", prefix: "exports/", accountID: testAccountID},
		{name: "текущий каталог", key: "exports/" + testAccountID + "/./x", prefix: "exports/", accountID: testAccountID},
		{name: "обратный слеш", key: "exports/" + testAccountID + "/a\\b", prefix: "exports/", accountID: testAccountID},
		{name: "NUL", key: "exports/" + testAccountID + "/a\x00b", prefix: "exports/", accountID: testAccountID},
		{name: "слишком длинный", key: "exports/" + testAccountID + "/" + strings.Repeat("a", 1100), prefix: "exports/", accountID: testAccountID},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := validObjectKey(test.key, test.prefix, test.accountID); got != test.want {
				t.Fatalf("validObjectKey(%q) = %t, ожидалось %t", test.key, got, test.want)
			}
		})
	}
}

func TestProcessDueWithoutDependencies(t *testing.T) {
	if _, err := New(nil, nil).ProcessDue(t.Context(), nil); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("ProcessDue без зависимостей вернул %v, ожидалась ErrUnavailable", err)
	}
}
