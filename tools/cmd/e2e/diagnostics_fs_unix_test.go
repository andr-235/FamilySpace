//go:build !windows

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDiagPermissionsUnix(t *testing.T) {
	t.Parallel()
	base := filepath.Join(t.TempDir(), "diag")
	if err := ensureDiagBase(base, t.TempDir()); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(base)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Fatalf("права каталога: %o", info.Mode().Perm())
	}
	dir, err := createDiagRunDir(base, "20261207T101112Z-familyspace-e2e-deadbeef")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err := writeDiagFile(dir, "core-api.log", strings.NewReader("safe\n"), 1<<20, 1<<20, 0, now.Add(time.Minute), func() time.Time { return now }); err != nil {
		t.Fatal(err)
	}
	fileInfo, err := os.Stat(filepath.Join(dir, "core-api.log"))
	if err != nil {
		t.Fatal(err)
	}
	if fileInfo.Mode().Perm() != 0o600 {
		t.Fatalf("права файла: %o", fileInfo.Mode().Perm())
	}
}
