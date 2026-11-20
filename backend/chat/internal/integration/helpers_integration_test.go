//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	// chatDSNParameter — единственный источник тестовой конфигурации Chat.
	chatDSNParameter = "CHAT_DATABASE_DSN"
	// coreAPIURLParameter — адрес Core API внутри сети Compose; нужен только
	// проверке независимости сервисов.
	coreAPIURLParameter = "CORE_API_URL"

	// chatRole и chatDatabase — роль и база собственного сервиса Chat.
	chatRole     = "familyspace_chat"
	chatDatabase = "familyspace_chat"
	// coreRole и coreDatabase — роль и база Core API, к которым Chat доступа
	// иметь не должен.
	coreRole     = "familyspace_core"
	coreDatabase = "familyspace"

	// testSchemaPrefix отделяет временные схемы тестов от рабочих объектов.
	testSchemaPrefix = "fs_chat_it_"

	connectTimeout = 10 * time.Second
	cleanupTimeout = 15 * time.Second
)

var (
	testSchemaPattern = regexp.MustCompile(`^fs_chat_it_[0-9a-f]{16}$`)
	// Версия сервера журналируется один раз за прогон: это подтверждает, что
	// проверки выполняются против закреплённой PostgreSQL 18.7.
	logServerVersionOnce sync.Once
)

// chatDSN читает строку подключения из окружения. Отсутствие параметра —
// ошибка, а не пропуск теста: интеграционные проверки не должны «проходить»
// без PostgreSQL.
func chatDSN(t *testing.T) string {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv(chatDSNParameter))
	if dsn == "" {
		t.Fatalf("не задан %s: интеграционные тесты запускаются через docker compose run --rm chat-integration-test", chatDSNParameter)
	}
	return dsn
}

// dsnURL проверяет строку подключения без вывода её значения в сообщения.
func dsnURL(t *testing.T, dsn string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(dsn)
	// Ошибка url.Parse содержит исходную строку, поэтому она не печатается.
	if err != nil || parsed.Scheme == "" || parsed.Host == "" || strings.Trim(parsed.Path, "/") == "" {
		t.Fatalf("%s не является корректной строкой подключения postgres (значение не выводится)", chatDSNParameter)
	}
	return parsed
}

// sanitized убирает из текста ошибки строку подключения и пароль: ошибки
// драйвера и SQL не должны попадать в отчёт с учётными данными.
func sanitized(err error, dsn string) string {
	if err == nil {
		return ""
	}
	message := err.Error()
	if parsed, parseErr := url.Parse(dsn); parseErr == nil {
		if password, ok := parsed.User.Password(); ok && password != "" {
			message = strings.ReplaceAll(message, password, "***")
		}
		message = strings.ReplaceAll(message, dsn, "***")
	}
	return message
}

// assertNoSecrets проверяет, что текст не содержит строки подключения и пароля.
func assertNoSecrets(t *testing.T, label, text, dsn string) {
	t.Helper()
	secrets := []string{"postgres://", "postgresql://"}
	if parsed, err := url.Parse(dsn); err == nil {
		if password, ok := parsed.User.Password(); ok && password != "" {
			secrets = append(secrets, password)
		}
	}
	for _, secret := range secrets {
		if strings.Contains(text, secret) {
			t.Errorf("%s содержит строку подключения или пароль", label)
			return
		}
	}
}

// connect открывает соединение и закрывает его при завершении теста.
func connect(t *testing.T, dsn string) *pgx.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("не удалось подключиться к PostgreSQL: %s", sanitized(err, dsn))
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = conn.Close(closeCtx)
	})
	return conn
}

// requireChatRole гарантирует, что тесты выполняются ролью Chat без прав
// суперпользователя и на собственной базе: иначе проверка изоляции
// недействительна.
func requireChatRole(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()

	var (
		role          string
		database      string
		serverVersion string
		superuser     bool
	)
	err := conn.QueryRow(ctx,
		`SELECT current_user, current_database(), current_setting('server_version'),
		        (SELECT rolsuper FROM pg_roles WHERE rolname = current_user)`,
	).Scan(&role, &database, &serverVersion, &superuser)
	if err != nil {
		t.Fatalf("не удалось прочитать текущую роль PostgreSQL: %v", err)
	}
	logServerVersionOnce.Do(func() {
		t.Logf("PostgreSQL server_version=%s", serverVersion)
	})
	if superuser {
		t.Fatalf("тесты требуют роль %s без прав суперпользователя, получена роль %s", chatRole, role)
	}
	if role != chatRole {
		t.Fatalf("тесты требуют роль %s, получена роль %s", chatRole, role)
	}
	if database != chatDatabase {
		t.Fatalf("тесты требуют базу %s, получена база %s", chatDatabase, database)
	}
}

// testSchema — уникальная временная схема, созданная тестом.
type testSchema struct {
	name string
	// dsn содержит search_path этой схемы: goose создаёт служебную таблицу
	// версий внутри неё, не затрагивая public.
	dsn string
}

// newTestSchema создаёт уникальную схему с префиксом fs_chat_it_ и регистрирует
// удаление только этой схемы.
func newTestSchema(t *testing.T) testSchema {
	t.Helper()
	base := chatDSN(t)

	name := testSchemaPrefix + randomSuffix(t)
	if !testSchemaPattern.MatchString(name) {
		t.Fatalf("сгенерировано некорректное имя тестовой схемы %q", name)
	}

	guard := connect(t, base)
	requireChatRole(t, guard)

	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()

	var exists bool
	if err := guard.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, name,
	).Scan(&exists); err != nil {
		t.Fatalf("не удалось проверить отсутствие тестовой схемы: %s", sanitized(err, base))
	}
	if exists {
		t.Fatalf("тестовая схема %s уже существует: имя не уникально", name)
	}

	ident := pgx.Identifier{name}.Sanitize()
	if _, err := guard.Exec(ctx, "CREATE SCHEMA "+ident); err != nil {
		t.Fatalf("не удалось создать тестовую схему %s: %s", name, sanitized(err, base))
	}

	var owner string
	if err := guard.QueryRow(ctx,
		`SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = $1`, name,
	).Scan(&owner); err != nil {
		t.Fatalf("не удалось проверить владельца тестовой схемы: %s", sanitized(err, base))
	}
	if owner != chatRole {
		_, _ = guard.Exec(ctx, "DROP SCHEMA "+ident)
		t.Fatalf("созданная схема %s принадлежит %s, а не %s", name, owner, chatRole)
	}

	// Удаление регистрируется сразу после создания схемы: обычная ошибка
	// последующих проверок не должна оставлять временную схему.
	t.Cleanup(func() {
		dropTestSchema(t, base, name)
	})

	dsn := dsnWithParameters(t, base, map[string]string{"search_path": name})
	if got := currentSearchPath(t, dsn); got != name {
		t.Fatalf("search_path тестового подключения = %q, ожидался %q", got, name)
	}

	return testSchema{name: name, dsn: dsn}
}

func randomSuffix(t *testing.T) string {
	t.Helper()
	buffer := make([]byte, 8)
	if _, err := rand.Read(buffer); err != nil {
		t.Fatalf("не удалось получить случайное имя тестовой схемы: %v", err)
	}
	return hex.EncodeToString(buffer)
}

// dsnWithParameters добавляет параметры через разбор URL, а не конкатенацию.
func dsnWithParameters(t *testing.T, dsn string, parameters map[string]string) string {
	t.Helper()
	parsed := dsnURL(t, dsn)
	query := parsed.Query()
	for name, value := range parameters {
		query.Set(name, value)
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// dsnWithDatabase меняет только имя базы, сохраняя остальную конфигурацию.
func dsnWithDatabase(t *testing.T, dsn, database string) string {
	t.Helper()
	parsed := dsnURL(t, dsn)
	parsed.Path = "/" + database
	return parsed.String()
}

func currentSearchPath(t *testing.T, dsn string) string {
	t.Helper()
	conn := connect(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), connectTimeout)
	defer cancel()

	var value string
	if err := conn.QueryRow(ctx, "SHOW search_path").Scan(&value); err != nil {
		t.Fatalf("не удалось прочитать search_path: %s", sanitized(err, dsn))
	}
	return value
}

// dropTestSchema удаляет только схему, созданную тестом, и подтверждает, что
// она действительно исчезла.
func dropTestSchema(t *testing.T, baseDSN, name string) {
	t.Helper()
	if !testSchemaPattern.MatchString(name) {
		t.Errorf("отказ от удаления схемы %q: имя не соответствует тестовому шаблону", name)
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
	defer cancel()

	conn, err := pgx.Connect(ctx, baseDSN)
	if err != nil {
		t.Errorf("очистка: не удалось подключиться к PostgreSQL: %s", sanitized(err, baseDSN))
		return
	}
	defer func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer closeCancel()
		_ = conn.Close(closeCtx)
	}()

	var owner string
	err = conn.QueryRow(ctx,
		`SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = $1`, name,
	).Scan(&owner)
	if err != nil {
		t.Errorf("очистка: не удалось проверить тестовую схему %s: %s", name, sanitized(err, baseDSN))
		return
	}
	if owner != chatRole {
		t.Errorf("очистка: схема %s принадлежит %s — удаление отменено", name, owner)
		return
	}

	// CASCADE нужен из-за serial-последовательности служебной таблицы goose:
	// RESTRICT отказывается удалять схему с зависимостями. Схема создана этим
	// тестом, уникальна и проверена по владельцу выше, поэтому CASCADE удаляет
	// только её объекты.
	if _, err := conn.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{name}.Sanitize()+" CASCADE"); err != nil {
		t.Errorf("очистка: не удалось удалить тестовую схему %s: %s", name, sanitized(err, baseDSN))
		return
	}

	var remains bool
	if err := conn.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM pg_namespace WHERE nspname = $1)`, name,
	).Scan(&remains); err != nil {
		t.Errorf("очистка: не удалось подтвердить удаление схемы %s: %s", name, sanitized(err, baseDSN))
		return
	}
	if remains {
		t.Errorf("очистка: тестовая схема %s осталась после DROP SCHEMA", name)
	}
}

// schemaTableExists проверяет наличие отношения по имени через to_regclass.
func schemaTableExists(t *testing.T, ctx context.Context, conn *pgx.Conn, schema, table string) bool {
	t.Helper()
	var exists bool
	err := conn.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`,
		pgx.Identifier{schema, table}.Sanitize()).Scan(&exists)
	if err != nil {
		t.Fatalf("не удалось проверить наличие %s.%s: %v", schema, table, err)
	}
	return exists
}

// schemaTables возвращает отсортированный список таблиц схемы.
func schemaTables(t *testing.T, ctx context.Context, conn *pgx.Conn, schema string) []string {
	t.Helper()
	rows, err := conn.Query(ctx,
		`SELECT tablename FROM pg_tables WHERE schemaname = $1 ORDER BY tablename`, schema)
	if err != nil {
		t.Fatalf("не удалось прочитать таблицы схемы %s: %v", schema, err)
	}
	defer rows.Close()

	tables := make([]string, 0, 2)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("не удалось прочитать имя таблицы схемы %s: %v", schema, err)
		}
		tables = append(tables, name)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения таблиц схемы %s: %v", schema, err)
	}
	return tables
}

// publicRelation — объект public, снятый до и после теста.
type publicRelation struct {
	Name string
	Kind string
	OID  int64
}

func publicRelations(t *testing.T, ctx context.Context, conn *pgx.Conn) []publicRelation {
	t.Helper()
	rows, err := conn.Query(ctx, `
		SELECT c.relname, c.relkind::text, c.oid::bigint
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'public'
		ORDER BY c.relname`)
	if err != nil {
		t.Fatalf("не удалось прочитать объекты public: %v", err)
	}
	defer rows.Close()

	relations := make([]publicRelation, 0, 8)
	for rows.Next() {
		var relation publicRelation
		if err := rows.Scan(&relation.Name, &relation.Kind, &relation.OID); err != nil {
			t.Fatalf("не удалось прочитать объект public: %v", err)
		}
		relations = append(relations, relation)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения объектов public: %v", err)
	}
	return relations
}

// versionRow — запись служебной таблицы goose_db_version.
type versionRow struct {
	ID        int64
	VersionID int64
	IsApplied bool
	Tstamp    time.Time
}

// versionRows читает goose_db_version указанной схемы. Имя схемы подставляется
// только через кавычки pgx.Identifier.
func versionRows(t *testing.T, ctx context.Context, conn *pgx.Conn, schema string) []versionRow {
	t.Helper()
	qualified := pgx.Identifier{schema, "goose_db_version"}.Sanitize()
	rows, err := conn.Query(ctx, "SELECT id, version_id, is_applied, tstamp FROM "+qualified+" ORDER BY id")
	if err != nil {
		t.Fatalf("не удалось прочитать %s: %v", qualified, err)
	}
	defer rows.Close()

	versions := make([]versionRow, 0, 2)
	for rows.Next() {
		var row versionRow
		if err := rows.Scan(&row.ID, &row.VersionID, &row.IsApplied, &row.Tstamp); err != nil {
			t.Fatalf("не удалось прочитать запись %s: %v", qualified, err)
		}
		versions = append(versions, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("ошибка чтения %s: %v", qualified, err)
	}
	return versions
}

// migrationsDir находит production-каталог миграций в модуле Chat.
func migrationsDir(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("не удалось определить путь к production-каталогу миграций")
	}
	dir := filepath.Join(filepath.Dir(file), "..", "..", "migrations")
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		t.Fatalf("каталог миграций %s недоступен", dir)
	}
	return dir
}

// syncBuffer — безопасный для конкурентных записей журнал теста.
type syncBuffer struct {
	mu   sync.Mutex
	data bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.data.String()
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

// dsnAddress возвращает host:port из строки подключения для TCP-прокси.
func dsnAddress(t *testing.T, dsn string) string {
	t.Helper()
	parsed := dsnURL(t, dsn)
	port := parsed.Port()
	if port == "" {
		port = "5432"
	}
	return net.JoinHostPort(parsed.Hostname(), port)
}

func describeVersions(versions []versionRow) string {
	parts := make([]string, 0, len(versions))
	for _, version := range versions {
		parts = append(parts, fmt.Sprintf("id=%d version=%d applied=%t tstamp=%s",
			version.ID, version.VersionID, version.IsApplied,
			version.Tstamp.UTC().Format(time.RFC3339Nano)))
	}
	return strings.Join(parts, "; ")
}

// tcpRelay — прозрачный TCP-прокси между тестом и настоящей PostgreSQL.
//
// Реле не формирует ни одного ответа PostgreSQL: при открытом канале байты
// передаются без изменений, при закрытом новые соединения принимаются и сразу
// разрываются, а активные закрываются. Поэтому недоступность базы — реальная
// транспортная ошибка, а не заглушка проверки.
type tcpRelay struct {
	listener net.Listener
	upstream string

	mu     sync.Mutex
	paused bool
	closed bool
	pairs  map[*relayPair]struct{}
}

type relayPair struct {
	client   net.Conn
	upstream net.Conn
}

func newTCPRelay(t *testing.T, upstream string) *tcpRelay {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("не удалось открыть тестовый TCP-прокси: %v", err)
	}
	relay := &tcpRelay{
		listener: listener,
		upstream: upstream,
		pairs:    make(map[*relayPair]struct{}),
	}
	go relay.serve()
	t.Cleanup(relay.close)
	return relay
}

func (r *tcpRelay) address() string {
	return r.listener.Addr().String()
}

func (r *tcpRelay) serve() {
	for {
		client, err := r.listener.Accept()
		if err != nil {
			return
		}
		r.mu.Lock()
		blocked := r.paused || r.closed
		r.mu.Unlock()
		if blocked {
			_ = client.Close()
			continue
		}
		go r.bridge(client)
	}
}

func (r *tcpRelay) bridge(client net.Conn) {
	dialer := net.Dialer{Timeout: 5 * time.Second}
	upstream, err := dialer.Dial("tcp", r.upstream)
	if err != nil {
		_ = client.Close()
		return
	}

	pair := &relayPair{client: client, upstream: upstream}
	r.mu.Lock()
	if r.paused || r.closed {
		r.mu.Unlock()
		pair.close()
		return
	}
	r.pairs[pair] = struct{}{}
	r.mu.Unlock()

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(upstream, client)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, upstream)
		done <- struct{}{}
	}()
	<-done
	pair.close()
	<-done

	r.mu.Lock()
	delete(r.pairs, pair)
	r.mu.Unlock()
}

// pause разрывает активные соединения и блокирует новые.
func (r *tcpRelay) pause() {
	r.mu.Lock()
	r.paused = true
	pairs := make([]*relayPair, 0, len(r.pairs))
	for pair := range r.pairs {
		pairs = append(pairs, pair)
	}
	r.mu.Unlock()

	for _, pair := range pairs {
		pair.close()
	}
}

// resume возобновляет передачу байтов к настоящей PostgreSQL.
func (r *tcpRelay) resume() {
	r.mu.Lock()
	r.paused = false
	r.mu.Unlock()
}

func (r *tcpRelay) close() {
	r.mu.Lock()
	r.closed = true
	pairs := make([]*relayPair, 0, len(r.pairs))
	for pair := range r.pairs {
		pairs = append(pairs, pair)
	}
	r.mu.Unlock()

	_ = r.listener.Close()
	for _, pair := range pairs {
		pair.close()
	}
}

func (p *relayPair) close() {
	_ = p.client.Close()
	_ = p.upstream.Close()
}
