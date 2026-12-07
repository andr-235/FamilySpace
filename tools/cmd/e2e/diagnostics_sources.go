package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

type artifactSpec struct {
	name      string
	priority  int
	source    diagSource
	extract   func(string) (string, bool)
	truncated bool
}

type diagSource interface {
	writeTo(ctx context.Context, w io.Writer) error
}

type diagMemorySource struct {
	data []byte
}

func (s diagMemorySource) writeTo(_ context.Context, w io.Writer) error {
	_, err := w.Write(s.data)
	return err
}

type diagEnvKeysSource struct {
	path string
}

var envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// diagEnvKeysSource сохраняет только имена переменных временного env-файла.
// Значения не покидают память фильтра.
func (s diagEnvKeysSource) writeTo(_ context.Context, w io.Writer) error {
	if s.path == "" {
		_, _ = io.WriteString(w, "unavailable\n")
		return errDiagUnavailable
	}
	file, err := os.Open(s.path)
	if err != nil {
		_, _ = io.WriteString(w, "unavailable\n")
		return errDiagUnavailable
	}
	defer file.Close()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, _, ok := strings.Cut(line, "=")
		key = strings.TrimSpace(key)
		if ok && envKeyRe.MatchString(key) {
			if _, err := io.WriteString(w, key+"\n"); err != nil {
				return err
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return errDiagCommand
	}
	return nil
}

type diagCommandSource struct {
	name        string
	args        []string
	container   string
	onErrorText string
}

func (s diagCommandSource) writeTo(ctx context.Context, w io.Writer) error {
	if s.container != "" && !diagContainerAvailable(ctx, s.container) {
		_, _ = io.WriteString(w, "unavailable\n")
		return errDiagUnavailable
	}
	command := exec.CommandContext(ctx, s.name, s.args...)
	command.Stdout = w
	command.Stderr = w
	command.WaitDelay = 2 * time.Second
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.onErrorText != "" {
			_, _ = io.WriteString(w, s.onErrorText)
		}
		return errDiagCommand
	}
	return nil
}

type diagPsqlSource struct {
	container string
	query     string
}

func (s diagPsqlSource) writeTo(ctx context.Context, w io.Writer) error {
	if !diagContainerAvailable(ctx, s.container) {
		_, _ = io.WriteString(w, "unavailable\n")
		return errDiagUnavailable
	}
	output, err := runCommandBounded(ctx, 4<<20, "docker", "exec", s.container,
		"psql", "-U", "postgres", "-d", "familyspace", "-Atc", s.query)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_, _ = io.WriteString(w, "query_failed\n")
		return errDiagCommand
	}
	_, err = w.Write(output)
	return err
}

type diagComposePSSource struct {
	args     func() []string
	expected []string
}

func (s diagComposePSSource) writeTo(ctx context.Context, w io.Writer) error {
	output, err := runCommandBounded(ctx, 2<<20, "docker", s.args()...)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		_, _ = io.WriteString(w, "unavailable\n")
		return errDiagUnavailable
	}
	present := make(map[string]struct{})
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) > 0 && fields[0] != "" {
			present[fields[0]] = struct{}{}
		}
		if _, err := io.WriteString(w, line+"\n"); err != nil {
			return err
		}
	}
	for _, service := range s.expected {
		if _, ok := present[service]; ok {
			continue
		}
		if _, err := fmt.Fprintf(w, "%s\tunavailable\n", service); err != nil {
			return err
		}
	}
	return nil
}

func runCommandBounded(ctx context.Context, limit int64, name string, args ...string) ([]byte, error) {
	command := exec.CommandContext(ctx, name, args...)
	command.WaitDelay = 2 * time.Second
	capture := newDiagCapture(int(limit))
	command.Stdout = capture
	command.Stderr = capture
	err := command.Run()
	return capture.Bytes(), err
}

// diagContainerAvailable использует точечный inspect только для состояния:
// полный docker inspect и раскрытие конфигурации контейнера запрещены.
func diagContainerAvailable(ctx context.Context, container string) bool {
	output, err := runCommandBounded(ctx, 4096, "docker", "inspect", "--format", "{{.State.Status}}", container)
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(output)) != ""
}

const postgresLocksQuery = `
SELECT 'locktype='||locktype||',mode='||mode||',granted='||granted||',count='||count(*)
FROM pg_locks
WHERE locktype = 'advisory'
GROUP BY locktype, mode, granted
ORDER BY mode, granted;
SELECT 'locks_waiting='||count(*) FROM pg_locks WHERE NOT granted;
SELECT 'oldest_xact_seconds='||coalesce(max(extract(epoch FROM (now()-xact_start)))::bigint,0)
FROM pg_stat_activity
WHERE datname = current_database() AND xact_start IS NOT NULL;
SELECT 'deadlocks='||coalesce(sum(deadlocks),0)
FROM pg_stat_database
WHERE datname = current_database();
`

const purgeStateQuery = `
SELECT 'spaces_state='||state||',count='||count(*) FROM spaces GROUP BY state ORDER BY state;
SELECT 'purging_age_seconds_min='||coalesce(min(extract(epoch FROM (now()-purge_started_at)))::bigint,0)
    ||',max='||coalesce(max(extract(epoch FROM (now()-purge_started_at)))::bigint,0)
FROM spaces WHERE state = 'purging';
SELECT 'purge_objects_total='||count(*)||',pending='||count(*) FILTER (WHERE deleted_at IS NULL)
FROM purge_objects;
SELECT 'export_artifacts_state='||state||',count='||count(*) FROM export_artifacts GROUP BY state ORDER BY state;
SELECT 'accounts_state='||state||',count='||count(*) FROM accounts GROUP BY state ORDER BY state;
SELECT 'audit_space_purge_started='||count(*) FROM audit_events WHERE event = 'space_purge_started';
`

func (s *suite) diagnosticArtifacts() []artifactSpec {
	expected := []string{
		"postgres", "migrate-core", "core-api", "migrate-chat",
		"chat", "gateway", "storage", "storage-init",
	}
	specs := []artifactSpec{
		{name: "e2e.out.log", priority: 10, source: diagMemorySource{data: s.outCapture.Bytes()}, truncated: s.outCapture.Truncated()},
		{name: "e2e.err.log", priority: 10, source: diagMemorySource{data: s.errCapture.Bytes()}, truncated: s.errCapture.Truncated()},
		{name: "core-api.log", priority: 20, source: s.diagLogSource("core-api")},
		{name: "postgres.log", priority: 30, source: s.diagLogSource("postgres"), extract: postgresExtract},
		{name: "gateway.log", priority: 40, source: s.diagLogSource("gateway")},
		{name: "storage.log", priority: 50, source: s.diagLogSource("storage")},
		{name: "chat.log", priority: 60, source: s.diagLogSource("chat")},
		{name: "migrate-core.log", priority: 65, source: s.diagLogSource("migrate-core")},
		{name: "migrate-chat.log", priority: 65, source: s.diagLogSource("migrate-chat")},
		{name: "compose-ps.txt", priority: 70, source: diagComposePSSource{
			args: func() []string {
				return s.composeArgs("ps", "-a", "--format", "{{.Service}}\t{{.State}}\t{{.ExitCode}}\t{{.Health}}")
			},
			expected: expected,
		}},
		{name: "postgres-locks.txt", priority: 80, source: diagPsqlSource{
			container: s.container("postgres"),
			query:     postgresLocksQuery,
		}},
		{name: "purge-state.txt", priority: 80, source: diagPsqlSource{
			container: s.container("postgres"),
			query:     purgeStateQuery,
		}},
		{name: "env.keys.txt", priority: 90, source: diagEnvKeysSource{path: s.envFile}},
	}
	return specs
}

func (s *suite) diagLogSource(service string) diagCommandSource {
	return diagCommandSource{
		name:        "docker",
		args:        []string{"logs", "--timestamps", "--tail", "20000", s.container(service)},
		container:   s.container(service),
		onErrorText: "log_unavailable\n",
	}
}

var diagSecretEnvKeyRe = regexp.MustCompile(`(?i)(password|passwd|secret|token|access_key|secret_key)`)

// readEnvSecretValues возвращает значения только секретных переменных:
// остальные значения временного env-файла в фильтр не попадают.
func readEnvSecretValues(path string) []string {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer file.Close()
	values := make([]string, 0, 8)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !diagSecretEnvKeyRe.MatchString(key) {
			continue
		}
		value = strings.TrimSpace(value)
		if len(value) >= 4 {
			values = append(values, value)
		}
	}
	return values
}
