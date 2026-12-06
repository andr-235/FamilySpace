//go:build integration

package main

import (
	"bytes"
	"net"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestCoreProcessStopsOnRealSIGTERM запускает настоящий runServe отдельным
// процессом и проверяет D2: SIGTERM завершает Core с кодом 0, без отметки
// background_wait_timeout и без ожидания полного stop_grace_period.
func TestCoreProcessStopsOnRealSIGTERM(t *testing.T) {
	if os.Getenv("FS_CORE_SERVE_HELPER") == "1" {
		os.Exit(runServe())
	}
	if runtime.GOOS == "windows" {
		t.Skip("Windows не доставляет SIGTERM процессу: сценарий проверяется в Linux CI")
	}

	command := exec.Command(os.Args[0], "-test.run=^TestCoreProcessStopsOnRealSIGTERM$")
	command.Env = []string{
		"FS_CORE_SERVE_HELPER=1",
		// Недоступные адреса: проверяется жизненный цикл процесса, а не база или S3.
		"CORE_DATABASE_DSN=postgres://core:local-only@127.0.0.1:1/familyspace?sslmode=disable",
		"S3_ENDPOINT=http://127.0.0.1:1",
		"S3_REGION=us-east-1",
		"S3_ACCESS_KEY=local-only-access-key",
		"S3_SECRET_KEY=local-only-secret-key",
		"S3_BUCKET=familyspace-media",
		"SERVICE_INTERNAL_SECRET=" + strings.Repeat("s", 40),
	}
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr

	if err := command.Start(); err != nil {
		t.Fatalf("процесс Core не запущен: %v", err)
	}
	finished := false
	t.Cleanup(func() {
		if !finished {
			_ = command.Process.Kill()
			_ = command.Wait()
		}
	})

	waitListening(t, &stdout, &stderr)
	started := time.Now()
	if err := command.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM не отправлен: %v", err)
	}

	waitErr := make(chan error, 1)
	go func() { waitErr <- command.Wait() }()
	select {
	case err := <-waitErr:
		finished = true
		if err != nil {
			t.Fatalf("процесс завершился ошибкой: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
		}
	case <-time.After(20 * time.Second):
		_ = command.Process.Kill()
		t.Fatalf("процесс не завершился после SIGTERM\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
	}

	if elapsed := time.Since(started); elapsed > 15*time.Second {
		t.Fatalf("остановка заняла %s и вышла за внутренний предел 15 с", elapsed)
	}
	if !strings.Contains(stdout.String(), "сервис остановлен") {
		t.Fatalf("нет записи об остановке:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), `"background_wait_timeout":true`) {
		t.Fatalf("SIGTERM без зависших циклов отметил таймаут:\n%s", stdout.String())
	}
}

// waitListening ждёт, пока runServe откроет порт, и заодно проверяет, что
// процесс не завершился раньше времени.
func waitListening(t *testing.T, stdout, stderr *bytes.Buffer) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for {
		connection, err := net.DialTimeout("tcp", "127.0.0.1:8080", 100*time.Millisecond)
		if err == nil {
			_ = connection.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("процесс не открыл порт 8080\nstdout:\n%s\nstderr:\n%s", stdout.String(), stderr.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
}
