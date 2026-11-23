package spacedeletion

import (
	"testing"
	"time"
)

func TestEffectiveAtNeverEarlierThanNotBefore(t *testing.T) {
	t.Parallel()

	notBefore := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	earlier := notBefore.Add(-48 * time.Hour)
	got := EffectiveAt(notBefore, &earlier)
	if !got.Equal(notBefore) {
		t.Fatalf("EffectiveAt = %s, ожидался purge_not_before %s", got, notBefore)
	}

	later := notBefore.Add(36 * time.Hour)
	got = EffectiveAt(notBefore, &later)
	if !got.Equal(later) {
		t.Fatalf("EffectiveAt = %s, ожидался последний срок полномочий %s", got, later)
	}

	got = EffectiveAt(notBefore, nil)
	if !got.Equal(notBefore) {
		t.Fatalf("EffectiveAt без срока полномочий = %s, ожидался %s", got, notBefore)
	}
}

func TestEffectiveAtNormalizesToUTC(t *testing.T) {
	t.Parallel()

	zone := time.FixedZone("UTC+3", 3*60*60)
	notBefore := time.Date(2026, 12, 23, 13, 0, 0, 0, zone)
	got := EffectiveAt(notBefore, nil)
	if got.Location() != time.UTC {
		t.Fatalf("EffectiveAt вернул часовой пояс %s, ожидался UTC", got.Location())
	}
	if !got.Equal(notBefore) {
		t.Fatalf("EffectiveAt изменил момент времени: %s != %s", got, notBefore)
	}
}

func TestValidObjectKey(t *testing.T) {
	t.Parallel()

	allowed := map[string]struct{}{
		"11111111-1111-1111-1111-111111111111": {},
	}

	tests := []struct {
		name   string
		key    string
		prefix string
		want   bool
	}{
		{
			name:   "ключ пространства",
			key:    "exports/11111111-1111-1111-1111-111111111111/0123456789abcdef",
			prefix: "exports/",
			want:   true,
		},
		{
			name:   "другой аккаунт",
			key:    "exports/22222222-2222-2222-2222-222222222222/0123456789abcdef",
			prefix: "exports/",
			want:   false,
		},
		{
			name:   "чужой префикс",
			key:    "media/11111111-1111-1111-1111-111111111111/file",
			prefix: "exports/",
			want:   false,
		},
		{
			name:   "выход из каталога",
			key:    "exports/11111111-1111-1111-1111-111111111111/../secret",
			prefix: "exports/",
			want:   false,
		},
		{
			name:   "пустое имя объекта",
			key:    "exports/11111111-1111-1111-1111-111111111111/",
			prefix: "exports/",
			want:   false,
		},
		{
			name:   "без разделителя",
			key:    "exports/11111111-1111-1111-1111-111111111111",
			prefix: "exports/",
			want:   false,
		},
		{
			name:   "пустой префикс",
			key:    "exports/11111111-1111-1111-1111-111111111111/file",
			prefix: "",
			want:   false,
		},
	}

	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			if got := validObjectKey(test.key, test.prefix, allowed); got != test.want {
				t.Fatalf("validObjectKey(%q) = %t, ожидалось %t", test.key, got, test.want)
			}
		})
	}
}
