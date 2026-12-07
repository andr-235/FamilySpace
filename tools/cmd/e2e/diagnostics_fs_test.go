package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSanitizeProject(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in      string
		want    string
		wantErr bool
	}{
		{"familyspace-e2e", "familyspace-e2e", false},
		{"a b/c", "a-b-c", false},
		{"../../evil", "evil", false},
		{"", "", true},
		{".", "", true},
		{"..", "", true},
		{"...", "", true},
	}
	for _, test := range cases {
		got, err := sanitizeProject(test.in)
		if test.wantErr {
			if err == nil {
				t.Fatalf("%q: ожидалась ошибка, получено %q", test.in, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("%q: %v", test.in, err)
		}
		if got != test.want {
			t.Fatalf("%q: получено %q, ожидалось %q", test.in, got, test.want)
		}
	}
}

func TestMakeRunID(t *testing.T) {
	t.Parallel()
	start := time.Date(2026, 12, 7, 10, 11, 12, 0, time.UTC)
	runID, err := makeRunID(start, "familyspace-e2e", bytes.NewReader([]byte{0xde, 0xad, 0xbe, 0xef}))
	if err != nil {
		t.Fatal(err)
	}
	if runID != "20261207T101112Z-familyspace-e2e-deadbeef" {
		t.Fatalf("runID: %s", runID)
	}
	if !diagRunIDRe.MatchString(runID) {
		t.Fatalf("runID не соответствует строгому формату: %s", runID)
	}
	if _, err := makeRunID(start, "familyspace-e2e", bytes.NewReader(nil)); err == nil {
		t.Fatal("пустой crypto/rand не должен давать fallback")
	}
}

func TestCreateDiagRunDirCollision(t *testing.T) {
	t.Parallel()
	base := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	runID := "20261207T101112Z-familyspace-e2e-deadbeef"
	first, err := createDiagRunDir(base, runID)
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(first, "marker.txt")
	if err := os.WriteFile(marker, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := createDiagRunDir(base, runID)
	if err != nil {
		t.Fatal(err)
	}
	if first == second {
		t.Fatal("каталог перезаписан")
	}
	if !strings.HasSuffix(second, "-1") {
		t.Fatalf("нет суффикса коллизии: %s", second)
	}
	data, err := os.ReadFile(marker)
	if err != nil || string(data) != "first" {
		t.Fatalf("содержимое первого каталога изменено: %q, %v", data, err)
	}
}

func TestCreateDiagRunDirRejectsTraversal(t *testing.T) {
	t.Parallel()
	base := filepath.Join(t.TempDir(), "diag")
	if err := os.Mkdir(base, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, runID := range []string{"../evil", "a/b", "20261207T101112Z-a/b-deadbeef", ""} {
		if _, err := createDiagRunDir(base, runID); err == nil {
			t.Fatalf("runID %q принят", runID)
		}
	}
}

func TestEnsureDiagBaseRejectsRepository(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	base := filepath.Join(repo, "diagnostics")
	if err := ensureDiagBase(base, repo); err == nil {
		t.Fatal("каталог внутри репозитория принят")
	}
}

func TestEnsureDiagBaseRejectsOutsideTemp(t *testing.T) {
	t.Parallel()
	base := filepath.Join(filepath.Dir(os.TempDir()), "familyspace-diag-outside-test")
	if err := ensureDiagBase(base, t.TempDir()); err == nil {
		t.Fatal("каталог вне os.TempDir принят")
	}
}

func TestCheckNoLinkComponentsIntermediate(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	outside := t.TempDir()
	link := filepath.Join(root, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("символическая ссылка недоступна: %v", err)
	}
	if err := checkNoLinkComponents(root, filepath.Join(link, "run")); err == nil {
		t.Fatal("промежуточная ссылка не отклонена")
	}
}

func TestEnsureDiagBaseRejectsSymlinkBase(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	target := filepath.Join(parent, "real")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(parent, "diag")
	if err := os.Symlink(target, base); err != nil {
		t.Skipf("символическая ссылка недоступна: %v", err)
	}
	if err := ensureDiagBase(base, t.TempDir()); err == nil {
		t.Fatal("базовый каталог-ссылка принят")
	}
}

func TestWriteDiagFileNoOverwrite(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "core-api.log")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_, err := writeDiagFile(dir, "core-api.log", bytes.NewReader([]byte("new")), 1<<20, 1<<20, 0, now.Add(time.Minute), func() time.Time { return now })
	if err == nil {
		t.Fatal("существующий файл перезаписан")
	}
	data, _ := os.ReadFile(path)
	if string(data) != "original" {
		t.Fatalf("содержимое изменено: %q", data)
	}
}

func TestWriteDiagFileRejectsTraversalName(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now()
	for _, name := range []string{"../evil.log", "a/b.log", "", ".", ".."} {
		if _, err := writeDiagFile(dir, name, bytes.NewReader([]byte("x")), 1<<20, 1<<20, 0, now.Add(time.Minute), func() time.Time { return now }); err == nil {
			t.Fatalf("имя %q принято", name)
		}
	}
}

func TestWriteDiagFileLimits(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Now()
	_, err := writeDiagFile(dir, "a.log", bytes.NewReader(bytes.Repeat([]byte("x"), 100)), 10, 1<<20, 0, now.Add(time.Minute), func() time.Time { return now })
	if !errors.Is(err, errDiagLimit) {
		t.Fatalf("лимит файла: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(dir, "a.log")); !os.IsNotExist(statErr) {
		t.Fatal("частичный файл оставлен после лимита")
	}
	_, err = writeDiagFile(dir, "b.log", bytes.NewReader(bytes.Repeat([]byte("x"), 100)), 1<<20, 50, 0, now.Add(time.Minute), func() time.Time { return now })
	if !errors.Is(err, errDiagBudget) {
		t.Fatalf("лимит каталога: %v", err)
	}
}

func TestWriteDiagFileDeadline(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	past := time.Now().Add(-time.Second)
	_, err := writeDiagFile(dir, "a.log", bytes.NewReader([]byte("x")), 1<<20, 1<<20, 0, past, time.Now)
	if !errors.Is(err, errDiagBudget) {
		t.Fatalf("дедлайн: %v", err)
	}
}

func TestDiagDirIntactDetectsRemoval(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "run")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := diagDirIntact(dir); err != nil {
		t.Fatalf("существующий каталог: %v", err)
	}
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := diagDirIntact(dir); !errors.Is(err, errDiagUnsafePath) {
		t.Fatalf("удалённый каталог: %v", err)
	}
}

func TestStatusForWriteError(t *testing.T) {
	t.Parallel()
	cases := map[error]string{
		errDiagDiskFull: diagStatusOmittedDisk,
		errDiagBudget:   diagStatusOmittedBudget,
		errDiagLimit:    diagStatusOmittedLimit,
		errDiagCommand:  diagStatusError,
	}
	for err, want := range cases {
		if got := statusForWriteError(err); got != want {
			t.Fatalf("%v: %q, ожидалось %q", err, got, want)
		}
	}
}

func TestPlatformBaseRule(t *testing.T) {
	t.Parallel()
	if runtime.GOOS != "windows" {
		t.Skip("правило профиля пользователя относится к Windows")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := platformBaseAllowed(filepath.Join(os.TempDir(), "opencode", "familyspace-e2e-diagnostics")); err != nil {
		t.Fatalf("каталог внутри профиля отклонён: %v", err)
	}
	if err := platformBaseAllowed(filepath.Join(home, "outside-temp-diagnostics")); err == nil {
		t.Fatal("каталог вне os.TempDir принят")
	}
}
