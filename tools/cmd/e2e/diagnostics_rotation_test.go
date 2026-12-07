package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func rotationRunID(index int) string {
	return fmt.Sprintf("202611%02dT000000Z-familyspace-e2e-%08x", index+1, index)
}

func makeRotationDir(t *testing.T, base, name string, mod time.Time) string {
	t.Helper()
	path := filepath.Join(base, name)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, mod, mod); err != nil {
		t.Fatal(err)
	}
	return path
}

func listDirNames(t *testing.T, base string) []string {
	t.Helper()
	entries, err := os.ReadDir(base)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	return names
}

func TestRotationKeepsTenNewest(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	names := make([]string, 0, 12)
	for index := 0; index < 12; index++ {
		name := rotationRunID(index)
		names = append(names, name)
		makeRotationDir(t, base, name, now.Add(-time.Duration(12-index)*time.Hour))
	}
	removed, failed := rotateDiagRuns(diagRotationConfig{
		baseDir: base,
		current: names[len(names)-1],
		now:     now,
		maxAge:  7 * 24 * time.Hour,
		keep:    10,
	})
	if failed != 0 {
		t.Fatalf("ошибки удаления: %d", failed)
	}
	if removed != 2 {
		t.Fatalf("удалено %d, ожидалось 2", removed)
	}
	remaining := listDirNames(t, base)
	if len(remaining) != 10 {
		t.Fatalf("осталось %d каталогов: %v", len(remaining), remaining)
	}
	for _, name := range remaining {
		if name == names[0] || name == names[1] {
			t.Fatalf("старый каталог не удалён: %s", name)
		}
	}
}

func TestRotationRemovesExpiredDirectory(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	old := rotationRunID(0)
	fresh := rotationRunID(1)
	makeRotationDir(t, base, old, now.Add(-8*24*time.Hour))
	makeRotationDir(t, base, fresh, now.Add(-time.Hour))
	removed, failed := rotateDiagRuns(diagRotationConfig{
		baseDir: base,
		current: fresh,
		now:     now,
		maxAge:  7 * 24 * time.Hour,
		keep:    10,
	})
	if failed != 0 || removed != 1 {
		t.Fatalf("removed=%d failed=%d", removed, failed)
	}
	if _, err := os.Stat(filepath.Join(base, old)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("просроченный каталог не удалён")
	}
}

func TestRotationKeepsForeignFilesAndDirs(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	own := rotationRunID(0)
	makeRotationDir(t, base, own, now.Add(-time.Hour))
	foreignDir := filepath.Join(base, "foreign-dir")
	if err := os.Mkdir(foreignDir, 0o700); err != nil {
		t.Fatal(err)
	}
	foreignFile := filepath.Join(base, "foreign.txt")
	if err := os.WriteFile(foreignFile, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	rotateDiagRuns(diagRotationConfig{
		baseDir: base,
		current: own,
		now:     now,
		maxAge:  7 * 24 * time.Hour,
		keep:    1,
	})
	for _, path := range []string{foreignDir, foreignFile} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("чужой объект удалён: %s", path)
		}
	}
}

func TestRotationSkipsSymlink(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	outside := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	name := rotationRunID(0)
	link := filepath.Join(base, name)
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("символическая ссылка недоступна: %v", err)
	}
	removed, _ := rotateDiagRuns(diagRotationConfig{
		baseDir: base,
		current: rotationRunID(9),
		now:     now,
		maxAge:  7 * 24 * time.Hour,
		keep:    1,
	})
	if removed != 0 {
		t.Fatalf("ссылка удалена: %d", removed)
	}
	if _, err := os.Stat(link); err != nil {
		t.Fatal("ссылка исчезла")
	}
}

func TestRotationProtectsCurrentDirectory(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	current := rotationRunID(0)
	makeRotationDir(t, base, current, now.Add(-365*24*time.Hour))
	makeRotationDir(t, base, rotationRunID(1), now.Add(-time.Hour))
	removed, _ := rotateDiagRuns(diagRotationConfig{
		baseDir: base,
		current: current,
		now:     now,
		maxAge:  7 * 24 * time.Hour,
		keep:    1,
	})
	if removed != 0 {
		t.Fatalf("текущий каталог удалён: %d", removed)
	}
	if _, err := os.Stat(filepath.Join(base, current)); err != nil {
		t.Fatal("текущий каталог исчез")
	}
}

func TestRotationReportsRemoveError(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	old := rotationRunID(0)
	makeRotationDir(t, base, old, now.Add(-8*24*time.Hour))
	removed, failed := rotateDiagRuns(diagRotationConfig{
		baseDir: base,
		current: rotationRunID(1),
		now:     now,
		maxAge:  7 * 24 * time.Hour,
		keep:    10,
		removeAll: func(string) error {
			return errors.New("remove failed")
		},
	})
	if removed != 0 || failed != 1 {
		t.Fatalf("removed=%d failed=%d", removed, failed)
	}
	if _, err := os.Stat(filepath.Join(base, old)); err != nil {
		t.Fatal("каталог удалён при ошибке")
	}
}

func TestRotationStrictRunIDFormat(t *testing.T) {
	t.Parallel()
	if !diagRunIDRe.MatchString("20261207T101112Z-familyspace-e2e-deadbeef") {
		t.Fatal("корректный runID отклонён")
	}
	if !diagRunIDRe.MatchString("20261207T101112Z-familyspace-e2e-deadbeef-99") {
		t.Fatal("суффикс коллизии отклонён")
	}
	for _, name := range []string{"20261207T101112Z-familyspace-e2e-deadbeef-100", "foreign", "2026-familyspace-e2e-deadbeef"} {
		if diagRunIDRe.MatchString(name) {
			t.Fatalf("нестрогий runID принят: %s", name)
		}
	}
	if !strings.HasPrefix(rotationRunID(0), "202611") {
		t.Fatal("тестовый runID некорректен")
	}
}
