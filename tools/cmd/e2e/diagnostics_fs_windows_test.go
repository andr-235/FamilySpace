//go:build windows

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPlatformBaseOutsideProfileRejected(t *testing.T) {
	t.Parallel()
	if err := platformBaseAllowed(`C:\Windows\Temp\familyspace-e2e-diagnostics`); err == nil {
		t.Fatal("каталог вне профиля пользователя принят")
	}
}

func TestWindowsReparsePointDetected(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	target := filepath.Join(root, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("создание reparse point недоступно: %v", err)
	}
	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if !diagIsReparse(info) {
		t.Fatal("reparse point не распознан")
	}
}

func TestEnsureDiagBaseRejectsWindowsReparse(t *testing.T) {
	t.Parallel()
	parent := t.TempDir()
	target := filepath.Join(parent, "target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	base := filepath.Join(parent, "diag")
	if err := os.Symlink(target, base); err != nil {
		t.Skipf("создание reparse point недоступно: %v", err)
	}
	if err := ensureDiagBase(base, t.TempDir()); err == nil {
		t.Fatal("reparse point принят как базовый каталог")
	}
}
