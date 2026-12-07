package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	diagStatusSaved         = "saved"
	diagStatusTruncated     = "truncated"
	diagStatusOmittedLimit  = "omitted_limit"
	diagStatusOmittedBudget = "omitted_budget"
	diagStatusOmittedFilter = "omitted_filter_failed"
	diagStatusOmittedDisk   = "omitted_disk_full"
	diagStatusTimeout       = "timeout"
	diagStatusUnavailable   = "unavailable"
	diagStatusError         = "error"
)

// diagLimits — утверждённые параметры диагностики E2E (design §11.5).
type diagLimits struct {
	totalBudget      time.Duration
	commandTimeout   time.Duration
	maxInputBytes    int64
	maxFileBytes     int64
	maxDirBytes      int64
	maxWorkingMemory int64
	maxLineBytes     int
	metadataReserve  int64
	rotationAge      time.Duration
	rotationKeep     int
}

// diagCleanupTimeout ограничивает cleanup: после исчерпания бюджета
// контейнеры могут остаться, но FAIL и exit code не меняются.
const diagCleanupTimeout = 2 * time.Minute

// diagMetadataTimeReserve держит часть общего бюджета для checks.log и
// meta.txt: они объявлены первым приоритетом и не должны теряться из-за
// медленных команд. Значение урезается для малых тестовых бюджетов.
const diagMetadataTimeReserve = 5 * time.Second

func defaultDiagLimits() diagLimits {
	return diagLimits{
		totalBudget:      120 * time.Second,
		commandTimeout:   20 * time.Second,
		maxInputBytes:    20 << 20,
		maxFileBytes:     20 << 20,
		maxDirBytes:      100 << 20,
		maxWorkingMemory: 8 << 20,
		maxLineBytes:     64 << 10,
		metadataReserve:  2 << 20,
		rotationAge:      7 * 24 * time.Hour,
		rotationKeep:     10,
	}
}

type diagCheck struct {
	Passed bool
	Name   string
}

type diagArtifactResult struct {
	Name   string
	Status string
	Bytes  int64
}

type diagRunOptions struct {
	RepoRoot string
	Project  string
	Mode     string
	Port     int
	Keep     bool
	Result   string
	Passed   int
	Failed   int
	Started  time.Time
	Finished time.Time

	Secrets   []string
	Markers   []string
	Checks    []diagCheck
	Artifacts []artifactSpec

	Limits  diagLimits
	BaseDir string
	Now     func() time.Time
	Rand    io.Reader
	Warn    func(string)
}

type diagRunResult struct {
	Dir       string
	Artifacts []diagArtifactResult
	Err       error
}

type diagCollector struct {
	dir                 string
	limits              diagLimits
	rules               *diagFilterRules
	now                 func() time.Time
	deadline            time.Time
	metadataTimeReserve time.Duration
	written             int64
	full                bool
	warn                func(string)
}

func diagnosticsRequired(failed int, runErr error) bool {
	return failed > 0 || runErr != nil
}

func exitCodeFor(failed int, runErr error) int {
	if diagnosticsRequired(failed, runErr) {
		return 1
	}
	return 0
}

type finishPlan struct {
	Failed  bool
	Collect func()
	Cleanup func()
}

// finishRun задаёт единственный порядок завершения: диагностика строго до
// cleanup. Ни диагностика, ни cleanup не меняют исходный код возврата.
func finishRun(plan finishPlan) {
	if plan.Failed && plan.Collect != nil {
		plan.Collect()
	}
	if plan.Cleanup != nil {
		plan.Cleanup()
	}
}

func runBounded(timeout time.Duration, action func()) bool {
	done := make(chan struct{})
	go func() {
		defer close(done)
		action()
	}()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func diagWarnReason(err error) string {
	switch {
	case errors.Is(err, errDiagUnsafePath):
		return "небезопасный или недоступный каталог"
	case errors.Is(err, errDiagBudget):
		return "исчерпан общий бюджет"
	case errors.Is(err, errDiagDiskFull):
		return "недостаточно места"
	default:
		return "сбор пропущен"
	}
}

// diagCapture ограниченно запоминает stdout/stderr прогона. Полный поток
// никогда не накапливается без предела.
type diagCapture struct {
	mu        sync.Mutex
	buffer    bytes.Buffer
	max       int
	truncated bool
}

func newDiagCapture(max int) *diagCapture {
	return &diagCapture{max: max}
}

func (c *diagCapture) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	remaining := c.max - c.buffer.Len()
	if remaining <= 0 {
		c.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		_, _ = c.buffer.Write(p[:remaining])
		c.truncated = true
		return len(p), nil
	}
	_, _ = c.buffer.Write(p)
	return len(p), nil
}

func (c *diagCapture) Bytes() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]byte, c.buffer.Len())
	copy(out, c.buffer.Bytes())
	return out
}

// Truncated сообщает, что поток превысил предел памяти и хвост потерян.
// Статус артефакта обязан это отразить, иначе meta.txt завышает полноту.
func (c *diagCapture) Truncated() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.truncated
}

// diagOutput перенаправляет stdout/stderr через pipe в ограниченный буфер.
// Это единственный способ перехватить вывод fmt без изменения os.Stdout на
// не-файл; после остановки исходные файлы восстанавливаются.
type diagOutput struct {
	original *os.File
	writer   *os.File
	done     chan struct{}
	pipe     bool
}

func startDiagOutput(original *os.File, capture *diagCapture) *diagOutput {
	reader, writer, err := os.Pipe()
	if err != nil {
		return &diagOutput{original: original, writer: original}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = io.Copy(io.MultiWriter(original, capture), reader)
		_ = reader.Close()
	}()
	return &diagOutput{original: original, writer: writer, done: done, pipe: true}
}

// stop закрывает writer и ждёт слива ограниченное время: дочерний процесс
// (например, Chromium в UI-режиме) может унаследовать write-end и держать
// io.Copy живым. Диагностика и cleanup не должны зависать из-за этого.
func (d *diagOutput) stop() {
	if d == nil || !d.pipe || d.writer == nil {
		return
	}
	_ = d.writer.Close()
	select {
	case <-d.done:
	case <-time.After(2 * time.Second):
	}
	d.writer = nil
}

// runDiagnostics создаёт уникальный каталог, собирает артефакты и фиксирует
// их безопасный статус. Любая ошибка возвращается безопасной категорией.
func runDiagnostics(opts diagRunOptions) diagRunResult {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	limits := opts.Limits
	if limits.totalBudget <= 0 {
		limits = defaultDiagLimits()
	}
	project, err := sanitizeProject(opts.Project)
	if err != nil {
		return diagRunResult{Err: err}
	}
	if strings.EqualFold(project, "familyspace") {
		return diagRunResult{Err: errDiagUnsafePath}
	}
	started := opts.Started
	if started.IsZero() {
		started = now()
	}
	opts.Started = started
	if opts.Finished.IsZero() {
		opts.Finished = now()
	}
	runID, err := makeRunID(started, project, opts.Rand)
	if err != nil {
		return diagRunResult{Err: err}
	}
	base := opts.BaseDir
	if base == "" {
		base = filepath.Join(os.TempDir(), "opencode", "familyspace-e2e-diagnostics")
	}
	if err := ensureDiagBase(base, opts.RepoRoot); err != nil {
		return diagRunResult{Err: err}
	}
	dir, err := createDiagRunDir(base, runID)
	if err != nil {
		return diagRunResult{Err: err}
	}
	current := filepath.Base(dir)
	_, failed := rotateDiagRuns(diagRotationConfig{
		baseDir: base,
		current: current,
		now:     now(),
		maxAge:  limits.rotationAge,
		keep:    limits.rotationKeep,
	})
	if opts.Warn != nil && failed > 0 {
		opts.Warn(fmt.Sprintf("ротация не удалила каталогов: %d", failed))
	}

	collectStarted := now()
	rules := newDiagFilterRules(opts.Secrets, opts.Markers)
	metadataTimeReserve := diagMetadataTimeReserve
	if limits.totalBudget/4 < metadataTimeReserve {
		metadataTimeReserve = limits.totalBudget / 4
	}
	if metadataTimeReserve < 0 {
		metadataTimeReserve = 0
	}
	collector := &diagCollector{
		dir:                 dir,
		limits:              limits,
		rules:               rules,
		now:                 now,
		deadline:            now().Add(limits.totalBudget),
		metadataTimeReserve: metadataTimeReserve,
		warn:                opts.Warn,
	}
	artifacts := append([]artifactSpec(nil), opts.Artifacts...)
	sort.SliceStable(artifacts, func(i, j int) bool {
		if artifacts[i].priority != artifacts[j].priority {
			return artifacts[i].priority < artifacts[j].priority
		}
		return artifacts[i].name < artifacts[j].name
	})
	results := make([]diagArtifactResult, 0, len(artifacts)+2)
	for _, spec := range artifacts {
		result := collector.collect(spec)
		results = append(results, result)
		if collector.warn != nil && diagStatusIsOmission(result.Status) {
			collector.warn(fmt.Sprintf("%s: %s", result.Name, diagSafeWarn(result.Status)))
		}
	}
	checksData := buildChecksLog(opts.Checks, limits)
	checksResult := collector.writeGenerated("checks.log", checksData)
	results = append(results, checksResult)
	if collector.warn != nil && diagStatusIsOmission(checksResult.Status) {
		collector.warn(fmt.Sprintf("checks.log: %s", diagSafeWarn(checksResult.Status)))
	}

	metaData := buildMeta(opts, runID, limits, results, now().Sub(collectStarted))
	metaResult := collector.writeGenerated("meta.txt", metaData)
	results = append(results, metaResult)
	if collector.warn != nil && diagStatusIsOmission(metaResult.Status) {
		collector.warn(fmt.Sprintf("meta.txt: %s", diagSafeWarn(metaResult.Status)))
	}
	if err := diagDirIntact(dir); err != nil {
		return diagRunResult{Artifacts: results, Err: err}
	}
	return diagRunResult{Dir: dir, Artifacts: results}
}

// artifactDeadline ограничивает команды и файлы так, чтобы часть общего
// бюджета осталась на checks.log и meta.txt.
func (c *diagCollector) artifactDeadline() time.Time {
	deadline := c.deadline.Add(-c.metadataTimeReserve)
	if now := c.now(); deadline.Before(now) {
		return now
	}
	return deadline
}

func (c *diagCollector) commandDeadline() time.Time {
	deadline := c.now().Add(c.limits.commandTimeout)
	if artifactDeadline := c.artifactDeadline(); deadline.After(artifactDeadline) {
		deadline = artifactDeadline
	}
	return deadline
}

func statusForWriteError(err error) string {
	switch {
	case errors.Is(err, errDiagDiskFull):
		return diagStatusOmittedDisk
	case errors.Is(err, errDiagBudget):
		return diagStatusOmittedBudget
	case errors.Is(err, errDiagLimit):
		return diagStatusOmittedLimit
	default:
		return diagStatusError
	}
}

func (c *diagCollector) collect(spec artifactSpec) diagArtifactResult {
	result := diagArtifactResult{Name: spec.name}
	if c.full || !c.now().Before(c.artifactDeadline()) {
		result.Status = diagStatusOmittedBudget
		return result
	}
	spool, err := os.CreateTemp("", "familyspace-e2e-diag-*.tmp")
	if err != nil {
		result.Status = statusForWriteError(err)
		return result
	}
	spoolPath := spool.Name()
	defer func() {
		spool.Close()
		_ = os.Remove(spoolPath)
	}()
	writer := newDiagFilterWriter(spool, c.rules, spec.extract, c.limits.maxInputBytes, c.limits.maxFileBytes, c.limits.maxLineBytes)
	ctx, cancel := context.WithDeadline(context.Background(), c.commandDeadline())
	runErr := spec.source.writeTo(ctx, writer)
	cancel()
	writer.finish()
	if closeErr := spool.Close(); closeErr != nil && writer.err == nil {
		writer.err = closeErr
	}
	status := diagStatusSaved
	if writer.truncated {
		status = diagStatusTruncated
	}
	switch {
	case writer.err != nil:
		status = statusForWriteError(writer.err)
	case errors.Is(runErr, errDiagUnavailable):
		status = diagStatusUnavailable
	case errors.Is(runErr, errDiagCommand):
		if status == diagStatusSaved {
			status = diagStatusError
		}
	case runErr != nil:
		if errors.Is(runErr, context.DeadlineExceeded) {
			if !c.now().Before(c.artifactDeadline()) {
				status = diagStatusOmittedBudget
			} else {
				status = diagStatusTimeout
			}
		} else {
			status = diagStatusError
		}
	}
	if spec.truncated && status == diagStatusSaved {
		status = diagStatusTruncated
	}
	if status == diagStatusTimeout || status == diagStatusOmittedBudget {
		result.Status = status
		return result
	}
	if err := verifyDiagFile(spoolPath, c.rules); err != nil {
		result.Status = diagStatusOmittedFilter
		return result
	}
	source, err := openReadOnly(spoolPath)
	if err != nil {
		result.Status = diagStatusError
		return result
	}
	defer source.Close()
	limit := c.limits.maxDirBytes - c.limits.metadataReserve
	written, writeErr := writeDiagFile(c.dir, spec.name, source, c.limits.maxFileBytes, limit, c.written, c.artifactDeadline(), c.now)
	if writeErr != nil {
		// Бюджет каталога исчерпан: более низкие приоритеты не запускаются.
		if errors.Is(writeErr, errDiagBudget) {
			c.full = true
		}
		result.Status = statusForWriteError(writeErr)
		return result
	}
	c.written += written
	result.Bytes = written
	result.Status = status
	return result
}

// writeGenerated безопасно записывает сгенерированный текст (checks/meta),
// повторно проверяя его тем же фильтром. Резерв метаданных входит в общий
// лимит каталога и расходуется последним.
func (c *diagCollector) writeGenerated(name string, data []byte) diagArtifactResult {
	result := diagArtifactResult{Name: name}
	if !c.now().Before(c.deadline) {
		result.Status = diagStatusOmittedBudget
		return result
	}
	spool, err := os.CreateTemp("", "familyspace-e2e-diag-*.tmp")
	if err != nil {
		result.Status = statusForWriteError(err)
		return result
	}
	spoolPath := spool.Name()
	defer func() {
		spool.Close()
		_ = os.Remove(spoolPath)
	}()
	writer := newDiagFilterWriter(spool, c.rules, nil, c.limits.metadataReserve, c.limits.metadataReserve, c.limits.maxLineBytes)
	if _, err := writer.Write(data); err != nil {
		result.Status = statusForWriteError(err)
		return result
	}
	writer.finish()
	if closeErr := spool.Close(); closeErr != nil && writer.err == nil {
		writer.err = closeErr
	}
	if writer.err != nil {
		result.Status = statusForWriteError(writer.err)
		return result
	}
	if err := verifyDiagFile(spoolPath, c.rules); err != nil {
		result.Status = diagStatusOmittedFilter
		return result
	}
	source, err := openReadOnly(spoolPath)
	if err != nil {
		result.Status = diagStatusError
		return result
	}
	defer source.Close()
	written, writeErr := writeDiagFile(c.dir, name, source, c.limits.maxFileBytes, c.limits.maxDirBytes, c.written, c.deadline, c.now)
	if writeErr != nil {
		result.Status = statusForWriteError(writeErr)
		return result
	}
	c.written += written
	result.Bytes = written
	result.Status = diagStatusSaved
	return result
}

func buildChecksLog(checks []diagCheck, limits diagLimits) []byte {
	var builder strings.Builder
	const maxChecks = 5000
	truncated := false
	if len(checks) > maxChecks {
		// Хвост важнее начала: последние проверки чаще объясняют FAIL.
		checks = checks[len(checks)-maxChecks:]
		truncated = true
	}
	for index, check := range checks {
		if index >= maxChecks || int64(builder.Len()) >= limits.metadataReserve/2 {
			truncated = true
			break
		}
		state := "PASS"
		if !check.Passed {
			state = "FAIL"
		}
		builder.WriteString(state)
		builder.WriteByte(' ')
		builder.WriteString(check.Name)
		builder.WriteByte('\n')
	}
	if truncated {
		builder.WriteString("# checks.log: truncated\n")
	}
	return []byte(builder.String())
}

func buildMeta(opts diagRunOptions, runID string, limits diagLimits, results []diagArtifactResult, elapsed time.Duration) []byte {
	var builder strings.Builder
	fmt.Fprintf(&builder, "run_id=%s\n", runID)
	fmt.Fprintf(&builder, "project=%s\n", sanitizeOrEmpty(opts.Project))
	fmt.Fprintf(&builder, "mode=%s\n", opts.Mode)
	fmt.Fprintf(&builder, "port=%d\n", opts.Port)
	fmt.Fprintf(&builder, "keep=%t\n", opts.Keep)
	fmt.Fprintf(&builder, "result=%s\n", opts.Result)
	fmt.Fprintf(&builder, "passed=%d\n", opts.Passed)
	fmt.Fprintf(&builder, "failed=%d\n", opts.Failed)
	fmt.Fprintf(&builder, "started_utc=%s\n", opts.Started.UTC().Format(time.RFC3339))
	fmt.Fprintf(&builder, "finished_utc=%s\n", opts.Finished.UTC().Format(time.RFC3339))
	fmt.Fprintf(&builder, "diagnostics_elapsed_ms=%d\n", elapsed.Milliseconds())
	fmt.Fprintf(&builder, "limit_total_budget_seconds=%d\n", int64(limits.totalBudget/time.Second))
	fmt.Fprintf(&builder, "limit_command_timeout_seconds=%d\n", int64(limits.commandTimeout/time.Second))
	fmt.Fprintf(&builder, "limit_max_input_bytes=%d\n", limits.maxInputBytes)
	fmt.Fprintf(&builder, "limit_max_file_bytes=%d\n", limits.maxFileBytes)
	fmt.Fprintf(&builder, "limit_max_dir_bytes=%d\n", limits.maxDirBytes)
	fmt.Fprintf(&builder, "limit_max_working_memory_bytes=%d\n", limits.maxWorkingMemory)
	fmt.Fprintf(&builder, "limit_max_line_bytes=%d\n", limits.maxLineBytes)
	counts := map[string]int{}
	for _, result := range results {
		counts[result.Status]++
		fmt.Fprintf(&builder, "artifact.%s=%s,%d\n", result.Name, result.Status, result.Bytes)
	}
	fmt.Fprintf(&builder, "artifacts_total=%d\n", len(results))
	fmt.Fprintf(&builder, "artifacts_saved=%d\n", counts[diagStatusSaved])
	fmt.Fprintf(&builder, "artifacts_truncated=%d\n", counts[diagStatusTruncated])
	fmt.Fprintf(&builder, "artifacts_omitted=%d\n", counts[diagStatusOmittedBudget]+counts[diagStatusOmittedLimit]+counts[diagStatusOmittedFilter]+counts[diagStatusOmittedDisk])
	fmt.Fprintf(&builder, "artifacts_unavailable=%d\n", counts[diagStatusUnavailable])
	fmt.Fprintf(&builder, "artifacts_error=%d\n", counts[diagStatusError])
	return []byte(builder.String())
}

func sanitizeOrEmpty(project string) string {
	clean, err := sanitizeProject(project)
	if err != nil {
		return ""
	}
	return clean
}
