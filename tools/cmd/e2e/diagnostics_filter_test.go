package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiagFilterSanitizesForbiddenData(t *testing.T) {
	t.Parallel()
	const generated = "GeneratedSecret-0123456789"
	rules := newDiagFilterRules([]string{generated}, []string{"owner-e2e"})
	cases := []struct {
		name   string
		line   string
		absent []string
	}{
		{
			name:   "известный сгенерированный секрет",
			line:   "value=" + generated + "\n",
			absent: []string{generated},
		},
		{
			name:   "пароль",
			line:   `password=SuperSecret123` + "\n",
			absent: []string{"SuperSecret123"},
		},
		{
			name:   "хеш argon2",
			line:   `hash=$argon2id$v=19$m=65536,t=3,p=4$abcdef` + "\n",
			absent: []string{"$argon2id$"},
		},
		{
			name:   "DSN",
			line:   `dsn=postgres://user:pass@postgres:5432/familyspace?sslmode=disable` + "\n",
			absent: []string{"postgres://user:pass"},
		},
		{
			name:   "Authorization",
			line:   `Authorization: Bearer abcdefghijklmnop` + "\n",
			absent: []string{"abcdefghijklmnop"},
		},
		{
			name:   "Cookie",
			line:   `Cookie: fs_session=abcdefghijkl; Path=/` + "\n",
			absent: []string{"fs_session=abcdefghijkl"},
		},
		{
			name:   "Set-Cookie",
			line:   `Set-Cookie: fs_session=abcdefghijkl; HttpOnly` + "\n",
			absent: []string{"fs_session=abcdefghijkl"},
		},
		{
			name:   "CSRF",
			line:   `X-CSRF-Token: csrfvalue123456` + "\n",
			absent: []string{"csrfvalue123456"},
		},
		{
			name:   "учётные данные S3",
			line:   `S3_SECRET_KEY=abcdefghijklmnop` + "\n",
			absent: []string{"abcdefghijklmnop"},
		},
		{
			name:   "идентификатор",
			line:   `space_id=550e8400-e29b-41d4-a716-446655440000` + "\n",
			absent: []string{"550e8400-e29b-41d4-a716-446655440000"},
		},
		{
			name:   "SQL-литерал",
			line:   `statement: SELECT * FROM accounts WHERE login = 'owner-e2e'` + "\n",
			absent: []string{"owner-e2e"},
		},
		{
			name:   "ключ объекта",
			line:   `object=exports/2026/abcdef0123456789/file.zip` + "\n",
			absent: []string{"exports/2026/abcdef0123456789/file.zip"},
		},
		{
			name:   "логин и отображаемое имя",
			line:   `login=owner-e2e display_name=Владелец E2E` + "\n",
			absent: []string{"owner-e2e", "Владелец E2E"},
		},
	}
	for _, test := range cases {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := rules.sanitizeLine(test.line)
			for _, absent := range test.absent {
				if strings.Contains(got, absent) {
					t.Fatalf("в отфильтрованной строке осталось %q: %q", absent, got)
				}
			}
		})
	}
}

func TestDiagFilterJSONHeaders(t *testing.T) {
	t.Parallel()
	rules := newDiagFilterRules(nil, nil)
	const csrf = "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_abcd"
	cases := []struct {
		name   string
		line   string
		absent []string
	}{
		{
			name:   "JSON Cookie",
			line:   `{"level":"info","Cookie":["fs_session=abc123def456; fs_csrf=` + csrf + `"]}` + "\n",
			absent: []string{"abc123def456", csrf},
		},
		{
			name:   "JSON X-Csrf-Token",
			line:   `{"level":"info","X-Csrf-Token":["` + csrf + `"]}` + "\n",
			absent: []string{csrf},
		},
		{
			name:   "JSON Authorization",
			line:   `{"level":"info","authorization":["Bearer abcdefghijklmnopqrst"]}` + "\n",
			absent: []string{"abcdefghijklmnopqrst"},
		},
	}
	for _, test := range cases {
		test := test
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			got := rules.sanitizeLine(test.line)
			for _, absent := range test.absent {
				if strings.Contains(got, absent) {
					t.Fatalf("в отфильтрованной строке осталось %q: %q", absent, got)
				}
			}
		})
	}
}

func TestDiagFilterJSONHeaderArtifactSaved(t *testing.T) {
	t.Parallel()
	const csrf = "AbCdEfGhIjKlMnOpQrStUvWxYz0123456789-_abcd"
	result := newTestRun(t, []artifactSpec{
		{name: "gateway.log", priority: 1, source: testDiagSource{data: []byte(
			`{"level":"info","Cookie":["fs_session=abc123def456; fs_csrf=` + csrf + `"]}` + "\n",
		)}},
	}, testDiagLimits(), nil)
	if status := artifactStatus(result, "gateway.log"); status != diagStatusSaved {
		t.Fatalf("статус: %q", status)
	}
	text, ok := readArtifact(t, result.Dir, "gateway.log")
	if !ok {
		t.Fatal("артефакт отсутствует")
	}
	for _, absent := range []string{csrf, "abc123def456", "fs_csrf", "fs_session"} {
		if strings.Contains(text, absent) {
			t.Fatalf("в артефакте осталось %q: %q", absent, text)
		}
	}
}

func TestDiagFilterSecretAcrossWriteBoundary(t *testing.T) {
	t.Parallel()
	const secret = "BoundarySecret-0123456789"
	rules := newDiagFilterRules([]string{secret}, nil)
	var output bytes.Buffer
	writer := newDiagFilterWriter(&output, rules, nil, 1<<20, 1<<20, 4096)
	// Разбиваем секрет между двумя Write: фильтр обязан обработать строку целиком.
	if _, err := writer.Write([]byte("prefix " + secret[:7])); err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte(secret[7:] + " suffix\n")); err != nil {
		t.Fatal(err)
	}
	writer.finish()
	if strings.Contains(output.String(), secret) {
		t.Fatalf("секрет на границе буфера сохранён: %q", output.String())
	}
}

func TestDiagFilterMultiLineSecretRejected(t *testing.T) {
	t.Parallel()
	secret := "multiline\nsecret-value"
	limits := testDiagLimits()
	limits.maxInputBytes = 64 << 10
	result := newTestRun(t, []artifactSpec{
		{name: "core-api.log", priority: 1, source: testDiagSource{data: []byte("start " + secret + " end\n")}},
	}, limits, func(opts *diagRunOptions) {
		opts.Secrets = []string{secret}
	})
	if status := artifactStatus(result, "core-api.log"); status != diagStatusOmittedFilter {
		t.Fatalf("многострочный секрет не отклонён: %q", status)
	}
	if _, ok := readArtifact(t, result.Dir, "core-api.log"); ok {
		t.Fatal("артефакт с многострочным секретом записан")
	}
}

func TestDiagFilterLongLineNotSplit(t *testing.T) {
	t.Parallel()
	rules := newDiagFilterRules(nil, nil)
	var output bytes.Buffer
	writer := newDiagFilterWriter(&output, rules, nil, 1<<20, 1<<20, 64)
	long := strings.Repeat("x", 200)
	if _, err := writer.Write([]byte(long + "\n" + "short\n")); err != nil {
		t.Fatal(err)
	}
	writer.finish()
	if !writer.truncated {
		t.Fatal("длинная строка не отмечена truncated")
	}
	if strings.Contains(output.String(), strings.Repeat("x", 65)) {
		t.Fatalf("длинная строка разрезана: %q", output.String())
	}
	if !strings.Contains(output.String(), "short") {
		t.Fatalf("следующая строка потеряна: %q", output.String())
	}
}

func TestDiagFilterRecheckRejectsRawSecret(t *testing.T) {
	t.Parallel()
	rules := newDiagFilterRules([]string{"RecheckSecret-123"}, nil)
	path := t.TempDir() + string(os.PathSeparator) + "raw.log"
	if err := os.WriteFile(path, []byte("value RecheckSecret-123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyDiagFile(path, rules); err == nil {
		t.Fatal("повторная проверка не нашла известный секрет")
	}
	if err := os.WriteFile(path, []byte("value {secret}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyDiagFile(path, rules); err != nil {
		t.Fatalf("повторная проверка отклонила безопасный текст: %v", err)
	}
}

func TestDiagFilterProseBearerNotRejected(t *testing.T) {
	t.Parallel()
	// Регрессия: «Bearer token» в конце строки и метка времени в следующей не
	// должны склеиваться в ложный заголовок авторизации.
	result := newTestRun(t, []artifactSpec{
		{name: "storage.log", priority: 1, source: testDiagSource{data: []byte(
			"IAM gRPC service is UNAUTHENTICATED; set key to require an admin Bearer token\n" +
				"2026-12-07T08:55:16.131949530Z I1207 grpc_client_server.go:171 gRPC\n",
		)}},
	}, testDiagLimits(), nil)
	if status := artifactStatus(result, "storage.log"); status != diagStatusSaved {
		t.Fatalf("прозаический Bearer отклонён: %q", status)
	}
}

func TestDiagFilterSplitBearerRejected(t *testing.T) {
	t.Parallel()
	result := newTestRun(t, []artifactSpec{
		{name: "core-api.log", priority: 1, source: testDiagSource{data: []byte(
			"prefix Bearer abc\n" +
				"defghijklmnopqrstuvwxyz\n",
		)}},
	}, testDiagLimits(), nil)
	if status := artifactStatus(result, "core-api.log"); status != diagStatusOmittedFilter {
		t.Fatalf("разделённый Bearer не отклонён: %q", status)
	}
}

func TestDiagFilterSQLArtifactRejected(t *testing.T) {
	t.Parallel()
	result := newTestRun(t, []artifactSpec{
		{name: "postgres.log", priority: 1, source: testDiagSource{data: []byte(
			"2026-12-07 10:00:00 UTC LOG:  statement: SELECT * FROM accounts WHERE login = 'x'\n",
		)}},
	}, testDiagLimits(), nil)
	if status := artifactStatus(result, "postgres.log"); status != diagStatusOmittedFilter {
		t.Fatalf("SQL-текст не отклонён повторной проверкой: %q", status)
	}
}

func TestDiagFilterSecretSplitAcrossLinesRejected(t *testing.T) {
	t.Parallel()
	result := newTestRun(t, []artifactSpec{
		{name: "core-api.log", priority: 1, source: testDiagSource{data: []byte(
			"dsn=postgres:/\n/user:pass@postgres:5432/familyspace\n",
		)}},
	}, testDiagLimits(), nil)
	if status := artifactStatus(result, "core-api.log"); status != diagStatusOmittedFilter {
		t.Fatalf("DSN, разделённый переводом строки, не отклонён: %q", status)
	}
	if _, ok := readArtifact(t, result.Dir, "core-api.log"); ok {
		t.Fatal("артефакт с разделённым DSN записан")
	}
}

func TestPostgresExtractDropsSQLAndIdentifiers(t *testing.T) {
	t.Parallel()
	line := `2026-12-07 10:00:00.123 UTC [42] ERROR:  relation "accounts" does not exist SQLSTATE 42P01`
	got, ok := postgresExtract(line)
	if !ok {
		t.Fatal("строка ERROR не распознана")
	}
	for _, forbidden := range []string{"accounts", "relation", "[42]", "does not exist"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("в извлечении осталось %q: %q", forbidden, got)
		}
	}
	if !strings.Contains(got, "ERROR") || !strings.Contains(got, "sqlstate=42P01") {
		t.Fatalf("извлечение потеряло уровень или SQLSTATE: %q", got)
	}
	if _, ok := postgresExtract(`2026-12-07 10:00:00 UTC LOG:  statement: SELECT 1`); !ok {
		t.Fatal("LOG-строка должна сохранять только уровень")
	}
}

func TestDiagFilterNoRawSpoolLeftBehind(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMP", temp)
	t.Setenv("TEMP", temp)
	t.Setenv("TMPDIR", temp)
	repo := filepath.Join(temp, "repo")
	base := filepath.Join(temp, "diagnostics")
	if err := os.MkdirAll(repo, 0o700); err != nil {
		t.Fatal(err)
	}
	result := newTestRun(t, []artifactSpec{
		{name: "core-api.log", priority: 1, source: testDiagSource{data: []byte("safe\n")}},
	}, testDiagLimits(), func(opts *diagRunOptions) {
		opts.RepoRoot = repo
		opts.BaseDir = base
	})
	if result.Err != nil {
		t.Fatalf("runDiagnostics: %v", result.Err)
	}
	entries, err := os.ReadDir(temp)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), "familyspace-e2e-diag-") && strings.HasSuffix(entry.Name(), ".tmp") {
			t.Fatalf("остался временный файл: %s", entry.Name())
		}
	}
}
