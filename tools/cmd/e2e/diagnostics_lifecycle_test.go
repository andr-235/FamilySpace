package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func testDiagLimits() diagLimits {
	limits := defaultDiagLimits()
	limits.totalBudget = 10 * time.Second
	limits.commandTimeout = 2 * time.Second
	limits.maxInputBytes = 64 << 10
	limits.maxFileBytes = 64 << 10
	limits.maxDirBytes = 1 << 20
	limits.maxWorkingMemory = 64 << 10
	limits.maxLineBytes = 4 << 10
	limits.metadataReserve = 64 << 10
	return limits
}

type testDiagSource struct {
	data  []byte
	err   error
	block bool
}

func (s testDiagSource) writeTo(ctx context.Context, w io.Writer) error {
	if len(s.data) > 0 {
		if _, err := w.Write(s.data); err != nil {
			return err
		}
	}
	if s.block {
		<-ctx.Done()
		return ctx.Err()
	}
	return s.err
}

type testUnavailableSource struct{}

func (testUnavailableSource) writeTo(_ context.Context, w io.Writer) error {
	_, _ = io.WriteString(w, "unavailable\n")
	return errDiagUnavailable
}

func newTestRun(t *testing.T, artifacts []artifactSpec, limits diagLimits, mutate func(*diagRunOptions)) diagRunResult {
	t.Helper()
	started := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	opts := diagRunOptions{
		RepoRoot:  t.TempDir(),
		Project:   "familyspace-e2e-test",
		Mode:      "api",
		Port:      18087,
		Result:    "FAIL",
		Passed:    1,
		Failed:    1,
		Started:   started,
		Finished:  started.Add(5 * time.Second),
		Checks:    []diagCheck{{Passed: true, Name: "1 setup"}, {Passed: false, Name: "2 fail"}},
		Artifacts: artifacts,
		Limits:    limits,
		BaseDir:   filepath.Join(t.TempDir(), "diag"),
		Now:       func() time.Time { return started.Add(10 * time.Second) },
		Rand:      bytes.NewReader([]byte{1, 2, 3, 4}),
	}
	if mutate != nil {
		mutate(&opts)
	}
	return runDiagnostics(opts)
}

func artifactStatus(result diagRunResult, name string) string {
	for _, artifact := range result.Artifacts {
		if artifact.Name == name {
			return artifact.Status
		}
	}
	return ""
}

func readArtifact(t *testing.T, dir, name string) (string, bool) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", false
		}
		t.Fatalf("чтение %s: %v", name, err)
	}
	return string(data), true
}

func TestDiagnosticsRequired(t *testing.T) {
	t.Parallel()
	if diagnosticsRequired(0, nil) {
		t.Fatal("PASS не должен требовать диагностику")
	}
	if !diagnosticsRequired(1, nil) {
		t.Fatal("FAIL должен требовать диагностику")
	}
	if !diagnosticsRequired(0, errors.New("run error")) {
		t.Fatal("ошибка прогона должна требовать диагностику")
	}
}

func TestFinishRunCollectsBeforeCleanup(t *testing.T) {
	t.Parallel()
	var order []string
	finishRun(finishPlan{
		Failed:  true,
		Collect: func() { order = append(order, "diagnostics") },
		Cleanup: func() { order = append(order, "cleanup") },
	})
	if strings.Join(order, ",") != "diagnostics,cleanup" {
		t.Fatalf("порядок завершения: %v", order)
	}
}

func TestFinishRunSuccessSkipsDiagnostics(t *testing.T) {
	t.Parallel()
	var order []string
	finishRun(finishPlan{
		Failed:  false,
		Collect: func() { order = append(order, "diagnostics") },
		Cleanup: func() { order = append(order, "cleanup") },
	})
	if strings.Join(order, ",") != "cleanup" {
		t.Fatalf("PASS не должен собирать диагностику: %v", order)
	}
}

func TestExitCodePreserved(t *testing.T) {
	t.Parallel()
	if code := exitCodeFor(0, nil); code != 0 {
		t.Fatalf("PASS: код %d", code)
	}
	if code := exitCodeFor(1, nil); code != 1 {
		t.Fatalf("FAIL: код %d", code)
	}
	if code := exitCodeFor(0, errors.New("error")); code != 1 {
		t.Fatalf("ошибка прогона: код %d", code)
	}
}

func TestDiagCaptureReportsTruncation(t *testing.T) {
	t.Parallel()
	capture := newDiagCapture(5)
	if _, err := capture.Write([]byte("0123456789")); err != nil {
		t.Fatal(err)
	}
	if !capture.Truncated() {
		t.Fatal("потеря хвоста не отмечена")
	}
	if string(capture.Bytes()) != "01234" {
		t.Fatalf("буфер: %q", capture.Bytes())
	}
}

func TestCleanupHangBounded(t *testing.T) {
	t.Parallel()
	block := make(chan struct{})
	defer close(block)
	if runBounded(10*time.Millisecond, func() { <-block }) {
		t.Fatal("зависание cleanup не ограничено")
	}
	if !runBounded(time.Second, func() {}) {
		t.Fatal("быстрый cleanup не завершился")
	}
}

func TestRunDiagnosticsCreatesUniqueDirectories(t *testing.T) {
	t.Parallel()
	limits := testDiagLimits()
	base := filepath.Join(t.TempDir(), "diag")
	repo := t.TempDir()
	started := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	makeRun := func() diagRunResult {
		return runDiagnostics(diagRunOptions{
			RepoRoot: repo,
			Project:  "familyspace-e2e-test",
			Result:   "FAIL",
			Failed:   1,
			Started:  started,
			Finished: started.Add(time.Second),
			Limits:   limits,
			BaseDir:  base,
			Now:      func() time.Time { return started.Add(10 * time.Second) },
			Rand:     bytes.NewReader([]byte{1, 2, 3, 4}),
		})
	}
	first := makeRun()
	if first.Err != nil {
		t.Fatalf("первый прогон: %v", first.Err)
	}
	second := makeRun()
	if second.Err != nil {
		t.Fatalf("второй прогон: %v", second.Err)
	}
	if first.Dir == second.Dir {
		t.Fatal("каталог диагностики перезаписан")
	}
	if !strings.HasSuffix(second.Dir, "-1") {
		t.Fatalf("нет суффикса коллизии: %s", second.Dir)
	}
}

func TestRunDiagnosticsUnsafeBaseSkipsCollection(t *testing.T) {
	t.Parallel()
	repo := t.TempDir()
	result := newTestRun(t, nil, testDiagLimits(), func(opts *diagRunOptions) {
		opts.RepoRoot = repo
		opts.BaseDir = filepath.Join(repo, "diagnostics")
	})
	if !errors.Is(result.Err, errDiagUnsafePath) {
		t.Fatalf("недоступный каталог: %v", result.Err)
	}
	if result.Dir != "" {
		t.Fatalf("каталог создан при небезопасном пути: %s", result.Dir)
	}
}

func TestRunDiagnosticsUnavailableArtifact(t *testing.T) {
	t.Parallel()
	result := newTestRun(t, []artifactSpec{
		{name: "postgres.log", priority: 1, source: testUnavailableSource{}},
	}, testDiagLimits(), nil)
	if result.Err != nil {
		t.Fatalf("runDiagnostics: %v", result.Err)
	}
	if status := artifactStatus(result, "postgres.log"); status != diagStatusUnavailable {
		t.Fatalf("статус: %q", status)
	}
	text, ok := readArtifact(t, result.Dir, "postgres.log")
	if !ok || !strings.Contains(text, "unavailable") {
		t.Fatalf("артефакт unavailable: %q", text)
	}
}

func TestMetaElapsedMeasuresCollection(t *testing.T) {
	t.Parallel()
	result := newTestRun(t, nil, testDiagLimits(), nil)
	if result.Err != nil {
		t.Fatalf("runDiagnostics: %v", result.Err)
	}
	meta, ok := readArtifact(t, result.Dir, "meta.txt")
	if !ok {
		t.Fatal("meta.txt отсутствует")
	}
	if !strings.Contains(meta, "diagnostics_elapsed_ms=0") {
		t.Fatalf("время сбора включает прогон: %q", meta)
	}
}

func TestRunDiagnosticsComposition(t *testing.T) {
	t.Parallel()
	result := newTestRun(t, []artifactSpec{
		{name: "core-api.log", priority: 1, source: testDiagSource{data: []byte("safe log line\n")}},
		{name: "purge-state.txt", priority: 2, source: testDiagSource{data: []byte("spaces_state=purged,count=1\n")}},
	}, testDiagLimits(), nil)
	if result.Err != nil {
		t.Fatalf("runDiagnostics: %v", result.Err)
	}
	if status := artifactStatus(result, "core-api.log"); status != diagStatusSaved {
		t.Fatalf("core-api.log: %q", status)
	}
	if status := artifactStatus(result, "checks.log"); status != diagStatusSaved {
		t.Fatalf("checks.log: %q", status)
	}
	if status := artifactStatus(result, "meta.txt"); status != diagStatusSaved {
		t.Fatalf("meta.txt: %q", status)
	}
	checks, _ := readArtifact(t, result.Dir, "checks.log")
	if !strings.Contains(checks, "PASS 1 setup") || !strings.Contains(checks, "FAIL 2 fail") {
		t.Fatalf("checks.log: %q", checks)
	}
	meta, _ := readArtifact(t, result.Dir, "meta.txt")
	for _, want := range []string{"run_id=", "result=FAIL", "artifact.core-api.log=saved"} {
		if !strings.Contains(meta, want) {
			t.Fatalf("meta.txt без %q: %q", want, meta)
		}
	}
}
