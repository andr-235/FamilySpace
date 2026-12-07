package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestArtifactMemoryTruncationStatus(t *testing.T) {
	t.Parallel()
	result := newTestRun(t, []artifactSpec{
		{name: "e2e.out.log", priority: 1, source: testDiagSource{data: []byte("safe output\n")}, truncated: true},
	}, testDiagLimits(), nil)
	if status := artifactStatus(result, "e2e.out.log"); status != diagStatusTruncated {
		t.Fatalf("статус: %q", status)
	}
}

func TestMetadataWrittenWhenArtifactBudgetExhausted(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	now := started
	limits := testDiagLimits()
	collector := &diagCollector{
		dir:                 t.TempDir(),
		limits:              limits,
		rules:               newDiagFilterRules(nil, nil),
		now:                 func() time.Time { return now },
		deadline:            started.Add(limits.totalBudget),
		metadataTimeReserve: 5 * time.Second,
	}
	late := sourceFunc(func(_ context.Context, w io.Writer) error {
		now = started.Add(9 * time.Second)
		_, err := io.WriteString(w, "late line\n")
		return err
	})
	artifact := collector.collect(artifactSpec{name: "core-api.log", priority: 1, source: late})
	if artifact.Status != diagStatusOmittedBudget {
		t.Fatalf("артефакт: %q", artifact.Status)
	}
	meta := collector.writeGenerated("meta.txt", []byte("result=FAIL\n"))
	if meta.Status != diagStatusSaved {
		t.Fatalf("meta.txt: %q", meta.Status)
	}
	if _, err := os.Stat(filepath.Join(collector.dir, "meta.txt")); err != nil {
		t.Fatalf("meta.txt отсутствует: %v", err)
	}
}

func TestDefaultDiagLimits(t *testing.T) {
	t.Parallel()
	limits := defaultDiagLimits()
	if limits.totalBudget != 120*time.Second {
		t.Fatalf("общий бюджет: %s", limits.totalBudget)
	}
	if limits.commandTimeout != 20*time.Second {
		t.Fatalf("timeout команды: %s", limits.commandTimeout)
	}
	if limits.maxInputBytes != 20<<20 || limits.maxFileBytes != 20<<20 {
		t.Fatalf("лимиты файла: %d/%d", limits.maxInputBytes, limits.maxFileBytes)
	}
	if limits.maxDirBytes != 100<<20 {
		t.Fatalf("лимит каталога: %d", limits.maxDirBytes)
	}
	if limits.maxWorkingMemory != 8<<20 {
		t.Fatalf("рабочая память: %d", limits.maxWorkingMemory)
	}
	if limits.maxLineBytes != 64<<10 {
		t.Fatalf("строка: %d", limits.maxLineBytes)
	}
	if limits.rotationAge != 7*24*time.Hour || limits.rotationKeep != 10 {
		t.Fatalf("ротация: %s/%d", limits.rotationAge, limits.rotationKeep)
	}
}

func TestArtifactInputTruncation(t *testing.T) {
	t.Parallel()
	limits := testDiagLimits()
	limits.maxInputBytes = 32
	limits.maxFileBytes = 32
	var data bytes.Buffer
	for index := 0; index < 10; index++ {
		data.WriteString("0123456789\n")
	}
	result := newTestRun(t, []artifactSpec{
		{name: "core-api.log", priority: 1, source: testDiagSource{data: data.Bytes()}},
	}, limits, nil)
	if status := artifactStatus(result, "core-api.log"); status != diagStatusTruncated {
		t.Fatalf("статус: %q", status)
	}
	text, ok := readArtifact(t, result.Dir, "core-api.log")
	if !ok {
		t.Fatal("артефакт отсутствует")
	}
	if len(text) > 32 {
		t.Fatalf("файл больше лимита: %d", len(text))
	}
}

func TestDirBudgetOmitsLowerPriorityAndKeepsMetadata(t *testing.T) {
	t.Parallel()
	limits := testDiagLimits()
	limits.maxDirBytes = 12000
	limits.metadataReserve = 4096
	// Данные не должны совпадать с фильтрами, иначе объём сократится.
	logLine := bytes.Repeat([]byte("log-entry-safe\n"), 400)
	result := newTestRun(t, []artifactSpec{
		{name: "core-api.log", priority: 1, source: testDiagSource{data: logLine}},
		{name: "chat.log", priority: 2, source: testDiagSource{data: logLine}},
	}, limits, nil)
	if status := artifactStatus(result, "core-api.log"); status != diagStatusSaved {
		t.Fatalf("core-api.log: %q", status)
	}
	if status := artifactStatus(result, "chat.log"); status != diagStatusOmittedBudget {
		t.Fatalf("chat.log: %q", status)
	}
	if status := artifactStatus(result, "checks.log"); status != diagStatusSaved {
		t.Fatalf("checks.log: %q", status)
	}
	if status := artifactStatus(result, "meta.txt"); status != diagStatusSaved {
		t.Fatalf("meta.txt: %q", status)
	}
	meta, _ := readArtifact(t, result.Dir, "meta.txt")
	if !containsAll(meta, "artifact.chat.log=omitted_budget", "artifact.checks.log=saved") {
		t.Fatalf("meta.txt без статусов: %q", meta)
	}
}

func TestTotalBudgetStopsCollection(t *testing.T) {
	t.Parallel()
	started := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	now := started
	limits := testDiagLimits()
	limits.totalBudget = time.Hour
	deadline := started.Add(limits.totalBudget)
	collector := &diagCollector{
		dir:      t.TempDir(),
		limits:   limits,
		rules:    newDiagFilterRules(nil, nil),
		now:      func() time.Time { return now },
		deadline: deadline,
	}
	first := collector.collect(artifactSpec{
		name:     "core-api.log",
		priority: 1,
		source:   testDiagSource{data: []byte("first\n")},
	})
	if first.Status != diagStatusSaved {
		t.Fatalf("core-api.log: %q", first.Status)
	}
	now = started.Add(2 * time.Hour)
	second := collector.collect(artifactSpec{
		name:     "chat.log",
		priority: 2,
		source:   testDiagSource{data: []byte("second\n")},
	})
	if second.Status != diagStatusOmittedBudget {
		t.Fatalf("chat.log: %q", second.Status)
	}
	if _, err := os.Stat(filepath.Join(collector.dir, "chat.log")); !os.IsNotExist(err) {
		t.Fatal("артефакт записан после исчерпания бюджета")
	}
}

func TestDirBudgetStopsLowerPrioritySources(t *testing.T) {
	t.Parallel()
	limits := testDiagLimits()
	limits.maxDirBytes = 600
	limits.metadataReserve = 100
	called := false
	collector := &diagCollector{
		dir:      t.TempDir(),
		limits:   limits,
		rules:    newDiagFilterRules(nil, nil),
		now:      time.Now,
		deadline: time.Now().Add(time.Minute),
	}
	first := collector.collect(artifactSpec{
		name:     "core-api.log",
		priority: 1,
		source:   testDiagSource{data: bytes.Repeat([]byte("log-entry-safe\n"), 40)},
	})
	if first.Status != diagStatusOmittedBudget {
		t.Fatalf("core-api.log: %q", first.Status)
	}
	second := collector.collect(artifactSpec{
		name:     "chat.log",
		priority: 2,
		source: sourceFunc(func(context.Context, io.Writer) error {
			called = true
			return nil
		}),
	})
	if second.Status != diagStatusOmittedBudget {
		t.Fatalf("chat.log: %q", second.Status)
	}
	if called {
		t.Fatal("источник низкого приоритета запущен после исчерпания бюджета")
	}
}

func TestCommandTimeoutStatus(t *testing.T) {
	t.Parallel()
	limits := testDiagLimits()
	limits.commandTimeout = 10 * time.Millisecond
	limits.totalBudget = time.Second
	result := newTestRun(t, []artifactSpec{
		{name: "core-api.log", priority: 1, source: testDiagSource{block: true}},
	}, limits, func(opts *diagRunOptions) {
		opts.Now = time.Now
	})
	if status := artifactStatus(result, "core-api.log"); status != diagStatusTimeout {
		t.Fatalf("статус: %q", status)
	}
}

func TestCommandTimeoutDoesNotExtendTotalBudget(t *testing.T) {
	t.Parallel()
	limits := testDiagLimits()
	limits.commandTimeout = 20 * time.Millisecond
	limits.totalBudget = 5 * time.Millisecond
	result := newTestRun(t, []artifactSpec{
		{name: "core-api.log", priority: 1, source: testDiagSource{block: true}},
	}, limits, func(opts *diagRunOptions) {
		opts.Now = time.Now
	})
	if status := artifactStatus(result, "core-api.log"); status != diagStatusOmittedBudget {
		t.Fatalf("статус: %q", status)
	}
}

type sourceFunc func(context.Context, io.Writer) error

func (f sourceFunc) writeTo(ctx context.Context, w io.Writer) error {
	return f(ctx, w)
}

func containsAll(text string, values ...string) bool {
	for _, value := range values {
		if !strings.Contains(text, value) {
			return false
		}
	}
	return true
}
