package export

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
)

func sampleSnapshot() snapshot {
	return snapshot{
		Account: accountSnapshot{
			ID:          "0f0e0d0c-0b0a-4908-8706-050403020100",
			Login:       "owner",
			DisplayName: "Владелец",
			State:       "active",
			CreatedAt:   time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC),
		},
		Membership: &membershipSnapshot{
			SpaceID:     "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d",
			Slot:        1,
			State:       "active",
			AuthorAlias: "Участник 1",
			JoinedAt:    time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC),
		},
		Notifications: []notificationSnapshot{
			{
				Kind:      "membership_excluded",
				Payload:   json.RawMessage(`{"reason":"excluded"}`),
				CreatedAt: time.Date(2026, 11, 21, 12, 30, 0, 0, time.UTC),
			},
		},
	}
}

func readArchive(t *testing.T, path string) map[string][]byte {
	t.Helper()

	reader, err := zip.OpenReader(path)
	if err != nil {
		t.Fatalf("архив не открыт: %v", err)
	}
	defer func() { _ = reader.Close() }()

	entries := make(map[string][]byte, len(reader.File))
	for _, file := range reader.File {
		if file.FileInfo().IsDir() {
			t.Fatalf("в архиве есть каталоговая запись %q", file.Name)
		}
		if !safeEntryName(file.Name) {
			t.Fatalf("в архиве недопустимый путь %q", file.Name)
		}
		if _, exists := entries[file.Name]; exists {
			t.Fatalf("в архиве повторяется путь %q", file.Name)
		}
		opened, err := file.Open()
		if err != nil {
			t.Fatalf("файл %q не открыт: %v", file.Name, err)
		}
		content, err := io.ReadAll(opened)
		if err != nil {
			_ = opened.Close()
			t.Fatalf("файл %q не прочитан: %v", file.Name, err)
		}
		if err := opened.Close(); err != nil {
			t.Fatalf("файл %q не закрыт: %v", file.Name, err)
		}
		entries[file.Name] = content
	}
	return entries
}

func TestBuildArchiveProducesVersionOneLayout(t *testing.T) {
	generated := time.Date(2026, 11, 22, 15, 4, 5, 123456789, time.UTC)
	dir := t.TempDir()

	built, err := buildArchive(dir, sampleSnapshot(), generated)
	if err != nil {
		t.Fatalf("buildArchive вернул ошибку: %v", err)
	}
	if built.size <= 0 {
		t.Fatalf("размер архива %d", built.size)
	}

	entries := readArchive(t, built.path)
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	sort.Strings(names)
	want := []string{accountName, manifestName, readmeName}
	sort.Strings(want)
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("файлы архива %v, ожидались %v", names, want)
	}

	var manifest manifestDocument
	if err := json.Unmarshal(entries[manifestName], &manifest); err != nil {
		t.Fatalf("manifest.json не разобран: %v", err)
	}
	if manifest.FormatVersion != 1 {
		t.Fatalf("format_version = %d, ожидалось 1", manifest.FormatVersion)
	}
	if !strings.Contains(string(entries[manifestName]), `"format_version": 1`) {
		t.Fatalf("manifest.json не фиксирует format_version 1: %s", entries[manifestName])
	}
	if manifest.GeneratedAt != "2026-11-22T15:04:05.123456Z" {
		t.Fatalf("generated_at = %q", manifest.GeneratedAt)
	}
	if manifest.AccountID != "0f0e0d0c-0b0a-4908-8706-050403020100" {
		t.Fatalf("account_id = %q", manifest.AccountID)
	}
	if manifest.SpaceID == nil || *manifest.SpaceID != "1a2b3c4d-5e6f-4a7b-8c9d-0e1f2a3b4c5d" {
		t.Fatalf("space_id = %v", manifest.SpaceID)
	}
	if manifest.Mode != "active" {
		t.Fatalf("mode = %q", manifest.Mode)
	}
	if manifest.Sections.Shared.Entries != 0 || manifest.Sections.Media.Entries != 0 {
		t.Fatalf("sections = %+v", manifest.Sections)
	}
	if len(manifest.Files) != 2 {
		t.Fatalf("files = %+v", manifest.Files)
	}

	sortedPaths := []string{manifest.Files[0].Path, manifest.Files[1].Path}
	if !sort.StringsAreSorted(sortedPaths) {
		t.Fatalf("files не отсортирован: %v", sortedPaths)
	}
	for _, file := range manifest.Files {
		content, ok := entries[file.Path]
		if !ok {
			t.Fatalf("манифест ссылается на отсутствующий файл %q", file.Path)
		}
		if file.Path == manifestName {
			t.Fatal("манифест не должен перечислять сам себя")
		}
		sum := sha256.Sum256(content)
		if file.SHA256 != hex.EncodeToString(sum[:]) {
			t.Fatalf("sha256 %q не совпадает", file.Path)
		}
		if file.Size != int64(len(content)) {
			t.Fatalf("size %q = %d, ожидалось %d", file.Path, file.Size, len(content))
		}
	}

	var manifestKeys map[string]json.RawMessage
	if err := json.Unmarshal(entries[manifestName], &manifestKeys); err != nil {
		t.Fatalf("ключи манифеста не разобраны: %v", err)
	}
	for _, key := range []string{"format_version", "generated_at", "account_id", "space_id", "mode", "files", "sections"} {
		if _, ok := manifestKeys[key]; !ok {
			t.Fatalf("в манифесте отсутствует обязательное поле %q", key)
		}
	}

	var account accountDocument
	if err := json.Unmarshal(entries[accountName], &account); err != nil {
		t.Fatalf("account.json не разобран: %v", err)
	}
	if account.Account.Login != "owner" || account.Membership == nil ||
		account.Membership.AuthorAlias != "Участник 1" {
		t.Fatalf("account.json = %+v", account)
	}
	if len(account.Notifications) != 1 || account.Notifications[0].Kind != "membership_excluded" {
		t.Fatalf("notifications = %+v", account.Notifications)
	}

	readme := string(entries[readmeName])
	for _, fragment := range []string{"720 часов", "одноразовая", "нет паролей"} {
		if !strings.Contains(readme, fragment) {
			t.Fatalf("README.txt не содержит %q", fragment)
		}
	}
}

func TestBuildArchiveExcludedWithoutMembershipKeepsNullsAndEmptyArrays(t *testing.T) {
	purge := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	value := snapshot{
		Account: accountSnapshot{
			ID:          "0f0e0d0c-0b0a-4908-8706-050403020100",
			Login:       "owner",
			DisplayName: "Владелец",
			State:       "pending_deletion",
			CreatedAt:   time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC),
			PurgeDueAt:  &purge,
		},
	}

	built, err := buildArchive(t.TempDir(), value, time.Date(2026, 11, 22, 15, 4, 5, 0, time.UTC))
	if err != nil {
		t.Fatalf("buildArchive вернул ошибку: %v", err)
	}
	entries := readArchive(t, built.path)

	var manifest manifestDocument
	if err := json.Unmarshal(entries[manifestName], &manifest); err != nil {
		t.Fatalf("manifest.json не разобран: %v", err)
	}
	if manifest.SpaceID != nil {
		t.Fatalf("space_id = %v, ожидался null", *manifest.SpaceID)
	}
	if manifest.Mode != "excluded" {
		t.Fatalf("mode = %q", manifest.Mode)
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal(entries[accountName], &raw); err != nil {
		t.Fatalf("account.json не разобран: %v", err)
	}
	if string(raw["membership"]) != "null" {
		t.Fatalf("membership = %s, ожидался null", raw["membership"])
	}
	if string(raw["notifications"]) != "[]" {
		t.Fatalf("notifications = %s, ожидался []", raw["notifications"])
	}
}

func TestBuildArchiveRejectsOversizedArchive(t *testing.T) {
	t.Parallel()

	_, err := buildArchiveWithLimit(t.TempDir(), sampleSnapshot(),
		time.Date(2026, 11, 22, 15, 4, 5, 0, time.UTC), 64)
	if !errors.Is(err, errArchiveTooLarge) {
		t.Fatalf("buildArchiveWithLimit вернул %v, ожидалась errArchiveTooLarge", err)
	}
}

func TestBoundedWriterStopsAtLimit(t *testing.T) {
	t.Parallel()

	var buffer strings.Builder
	writer := &boundedWriter{writer: &buffer, remaining: 4}
	written, err := writer.Write([]byte("abcdef"))
	if !errors.Is(err, errArchiveTooLarge) {
		t.Fatalf("Write вернул %v, ожидалась errArchiveTooLarge", err)
	}
	if written != 4 || buffer.String() != "abcd" {
		t.Fatalf("записано %d байт (%q), ожидалось 4 (abcd)", written, buffer.String())
	}
}

func TestFormatTimestampUsesUTCAndMicroseconds(t *testing.T) {
	location := time.FixedZone("UTC+10", 10*60*60)
	tests := []struct {
		name  string
		value time.Time
		want  string
	}{
		{"zero fraction", time.Date(2026, 11, 22, 15, 4, 5, 0, time.UTC), "2026-11-22T15:04:05Z"},
		{"nanoseconds truncated", time.Date(2026, 11, 22, 15, 4, 5, 123456789, time.UTC), "2026-11-22T15:04:05.123456Z"},
		{"trailing zeros removed", time.Date(2026, 11, 22, 15, 4, 5, 120000000, time.UTC), "2026-11-22T15:04:05.12Z"},
		{"offset converted", time.Date(2026, 11, 23, 1, 4, 5, 1000000, location), "2026-11-22T15:04:05.001Z"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := formatTimestamp(test.value); got != test.want {
				t.Fatalf("formatTimestamp = %q, ожидалось %q", got, test.want)
			}
		})
	}
}

func TestSafeEntryName(t *testing.T) {
	valid := []string{"README.txt", "account.json", "shared/a.txt", "media/2026/photo.jpg", "a.b-c_d/e"}
	for _, name := range valid {
		if !safeEntryName(name) {
			t.Errorf("safeEntryName(%q) = false", name)
		}
	}

	invalid := []string{"", "/x", "x/", "a//b", "../x", "a/../b", ".", "..", "a/./b", `a\b`, "a:b", "a\x00b", "a b", "a/"}
	for _, name := range invalid {
		if safeEntryName(name) {
			t.Errorf("safeEntryName(%q) = true", name)
		}
	}
}

func TestAuthorityExpiry(t *testing.T) {
	now := time.Date(2026, 11, 22, 15, 0, 0, 0, time.UTC)
	after := func(duration time.Duration) *time.Time {
		value := now.Add(duration)
		return &value
	}

	tests := []struct {
		name    string
		value   snapshot
		want    time.Time
		wantErr error
	}{
		{
			name: "действующий аккаунт получает 24 часа",
			value: snapshot{
				Account:    accountSnapshot{State: "active"},
				Membership: &membershipSnapshot{State: "active"},
				Space:      &spaceSnapshot{State: "active"},
			},
			want: now.Add(Lifetime),
		},
		{
			name: "исключённый аккаунт ограничен сроком очистки",
			value: snapshot{
				Account:    accountSnapshot{State: "pending_deletion", PurgeDueAt: after(time.Hour)},
				Membership: &membershipSnapshot{State: "ended", PurgeDueAt: after(time.Hour)},
			},
			want: now.Add(time.Hour),
		},
		{
			name: "активное членство в удаляемом пространстве ограничено purge_effective_at",
			value: snapshot{
				Account:    accountSnapshot{State: "active"},
				Membership: &membershipSnapshot{State: "active"},
				Space: &spaceSnapshot{
					State:            "pending_deletion",
					PurgeEffectiveAt: after(2 * time.Hour),
					PurgeNotBefore:   after(3 * time.Hour),
				},
			},
			want: now.Add(2 * time.Hour),
		},
		{
			name: "без purge_effective_at используется purge_not_before",
			value: snapshot{
				Account:    accountSnapshot{State: "active"},
				Membership: &membershipSnapshot{State: "active"},
				Space: &spaceSnapshot{
					State:          "pending_deletion",
					PurgeNotBefore: after(3 * time.Hour),
				},
			},
			want: now.Add(3 * time.Hour),
		},
		{
			name: "неизвестный срок пространства отвергается",
			value: snapshot{
				Account:    accountSnapshot{State: "active"},
				Membership: &membershipSnapshot{State: "active"},
				Space:      &spaceSnapshot{State: "pending_deletion"},
			},
			wantErr: ErrAuthorityUnknown,
		},
		{
			name: "очищаемое пространство не даёт экспорта",
			value: snapshot{
				Account:    accountSnapshot{State: "active"},
				Membership: &membershipSnapshot{State: "active"},
				Space:      &spaceSnapshot{State: "purging"},
			},
			wantErr: ErrAuthorityExpired,
		},
		{
			name: "очищенное пространство не даёт экспорта",
			value: snapshot{
				Account:    accountSnapshot{State: "active"},
				Membership: &membershipSnapshot{State: "active"},
				Space:      &spaceSnapshot{State: "purged"},
			},
			wantErr: ErrAuthorityExpired,
		},
		{
			name: "неизвестное состояние пространства отвергается",
			value: snapshot{
				Account:    accountSnapshot{State: "active"},
				Membership: &membershipSnapshot{State: "active"},
				Space:      &spaceSnapshot{State: "unexpected"},
			},
			wantErr: ErrAuthorityUnknown,
		},
		{
			name: "активное членство без пространства отвергается",
			value: snapshot{
				Account:    accountSnapshot{State: "active"},
				Membership: &membershipSnapshot{State: "active"},
			},
			wantErr: ErrAuthorityUnknown,
		},
		{
			name: "завершённое членство без срока очистки отвергается",
			value: snapshot{
				Account:    accountSnapshot{State: "active"},
				Membership: &membershipSnapshot{State: "ended"},
			},
			wantErr: ErrAuthorityUnknown,
		},
		{
			name: "истёкший срок очистки не даёт экспорта",
			value: snapshot{
				Account:    accountSnapshot{State: "pending_deletion", PurgeDueAt: after(-time.Second)},
				Membership: &membershipSnapshot{State: "ended", PurgeDueAt: after(-time.Second)},
			},
			wantErr: ErrAuthorityExpired,
		},
		{
			name: "отсутствующий срок очистки у pending_deletion отвергается",
			value: snapshot{
				Account: accountSnapshot{State: "pending_deletion"},
			},
			wantErr: ErrAuthorityUnknown,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := authorityExpiry(test.value, now)
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("ошибка = %v, ожидалась %v", err, test.wantErr)
			}
			if test.wantErr == nil && !got.Equal(test.want) {
				t.Fatalf("expires_at = %v, ожидалось %v", got, test.want)
			}
		})
	}
}

func TestTokenRoundTrip(t *testing.T) {
	token, err := newToken()
	if err != nil {
		t.Fatalf("newToken вернул ошибку: %v", err)
	}
	if len(token) != 43 {
		t.Fatalf("длина токена %d", len(token))
	}
	hash, err := tokenHash(token)
	if err != nil {
		t.Fatalf("tokenHash вернул ошибку: %v", err)
	}
	sum := sha256.Sum256([]byte(token))
	if string(hash) != string(sum[:]) {
		t.Fatal("хеш токена не совпадает с SHA-256")
	}

	for _, invalid := range []string{"", "short", token + "=", strings.Repeat("a", 100)} {
		if _, err := tokenHash(invalid); !errors.Is(err, ErrNotFound) {
			t.Fatalf("tokenHash(%q) = %v, ожидалась ErrNotFound", invalid, err)
		}
	}
}

func TestNewObjectKey(t *testing.T) {
	key, err := newObjectKey("0f0e0d0c-0b0a-4908-8706-050403020100", objectKeyPrefix)
	if err != nil {
		t.Fatalf("newObjectKey вернул ошибку: %v", err)
	}
	if !strings.HasPrefix(key, "exports/0f0e0d0c-0b0a-4908-8706-050403020100/") {
		t.Fatalf("ключ объекта %q", key)
	}
	if !regexp.MustCompile(`^exports/[0-9a-f-]{36}/[0-9a-f]{32}$`).MatchString(key) {
		t.Fatalf("ключ объекта имеет недопустимый формат %q", key)
	}
}
