package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestDiagEnvKeysSourceWritesOnlyNames(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + string(os.PathSeparator) + "e2e.env"
	content := "POSTGRES_PASSWORD=SuperSecret\nS3_ACCESS_KEY=access-value\n# comment\nPLAIN=plain-value\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := (diagEnvKeysSource{path: path}).writeTo(context.Background(), &output); err != nil {
		t.Fatal(err)
	}
	text := output.String()
	for _, key := range []string{"POSTGRES_PASSWORD", "S3_ACCESS_KEY", "PLAIN"} {
		if !strings.Contains(text, key) {
			t.Fatalf("нет имени %s: %q", key, text)
		}
	}
	for _, value := range []string{"SuperSecret", "access-value", "plain-value"} {
		if strings.Contains(text, value) {
			t.Fatalf("значение %q попало в артефакт: %q", value, text)
		}
	}
}

func TestDiagEnvKeysSourceUnavailable(t *testing.T) {
	t.Parallel()
	var output bytes.Buffer
	err := (diagEnvKeysSource{path: t.TempDir() + string(os.PathSeparator) + "missing.env"}).writeTo(context.Background(), &output)
	if err != errDiagUnavailable {
		t.Fatalf("ошибка: %v", err)
	}
	if !strings.Contains(output.String(), "unavailable") {
		t.Fatalf("нет отметки unavailable: %q", output.String())
	}
}

func TestReadEnvSecretValues(t *testing.T) {
	t.Parallel()
	path := t.TempDir() + string(os.PathSeparator) + "e2e.env"
	content := "POSTGRES_PASSWORD=SuperSecret\nS3_ACCESS_KEY=access-value\nS3_BUCKET=familyspace-media\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	values := readEnvSecretValues(path)
	joined := strings.Join(values, "|")
	if !strings.Contains(joined, "SuperSecret") || !strings.Contains(joined, "access-value") {
		t.Fatalf("секретные значения не собраны: %q", joined)
	}
	if strings.Contains(joined, "familyspace-media") {
		t.Fatalf("несекретное значение попало в фильтр: %q", joined)
	}
}

func TestDiagCommandSourceTimeout(t *testing.T) {
	t.Setenv("GO_WANT_DIAG_HELPER", "1")
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	var output bytes.Buffer
	source := diagCommandSource{
		name: os.Args[0],
		args: []string{"-test.run=TestDiagHelperProcess"},
	}
	err := source.writeTo(ctx, &output)
	if err == nil {
		t.Fatal("зависшая команда завершилась без ошибки")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ошибка не распознана как таймаут: %v", err)
	}
}

func TestRunCommandBoundedLimit(t *testing.T) {
	t.Setenv("GO_WANT_DIAG_HELPER_OUTPUT", "1")
	output, err := runCommandBounded(context.Background(), 10, os.Args[0], "-test.run=TestDiagHelperProcess")
	if err != nil {
		t.Fatalf("команда: %v", err)
	}
	if len(output) > 10 {
		t.Fatalf("вывод не ограничен: %d", len(output))
	}
}

// TestDiagHelperProcess — дочерний процесс для проверки timeout и лимита
// вывода без длительных реальных ожиданий.
func TestDiagHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_DIAG_HELPER_OUTPUT") == "1" {
		fmt.Fprint(os.Stdout, strings.Repeat("x", 1000))
		os.Exit(0)
	}
	if os.Getenv("GO_WANT_DIAG_HELPER") != "1" {
		return
	}
	fmt.Fprintln(os.Stdout, "helper-started")
	time.Sleep(10 * time.Second)
	os.Exit(0)
}

func TestDiagCommandSourceMissingContainer(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var output bytes.Buffer
	source := diagCommandSource{
		name:      "docker",
		args:      []string{"logs", "familyspace-e2e-diag-missing-container"},
		container: "familyspace-e2e-diag-missing-container",
	}
	err := source.writeTo(ctx, &output)
	if !errors.Is(err, errDiagUnavailable) {
		t.Fatalf("ошибка: %v", err)
	}
	if !strings.Contains(output.String(), "unavailable") {
		t.Fatalf("нет отметки unavailable: %q", output.String())
	}
}

func TestDiagContainerAvailableWithoutDocker(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("docker недоступен")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if diagContainerAvailable(ctx, "familyspace-e2e-nonexistent-container") {
		t.Fatal("несуществующий контейнер объявлен доступным")
	}
}
