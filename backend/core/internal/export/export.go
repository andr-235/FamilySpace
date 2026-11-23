// Package export собирает ZIP-архив данных аккаунта, хранит его в приватном
// префиксе S3 и выдаёт по одноразовому токену.
//
// В PostgreSQL сохраняется только SHA-256 токена; сырое значение возвращается
// клиенту один раз. Токен погашается условным UPDATE до чтения объекта из
// хранилища, поэтому повторная выдача одной ссылки невозможна даже при
// параллельных запросах.
package export

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/andr-235/familyspace/core/internal/storage"
)

const (
	// FormatVersion — утверждённая версия логического формата экспорта.
	FormatVersion = 1
	// Lifetime ограничивает срок жизни артефакта сверху.
	Lifetime = 24 * time.Hour
	// tokenBytes — размер случайного токена: 256 бит.
	tokenBytes = 32
	// objectKeyPrefix отделяет артефакты экспорта от прочих объектов бакета.
	objectKeyPrefix = "exports/"
	// contentTypeZIP — единственный тип содержимого артефакта.
	contentTypeZIP = "application/zip"
	// cleanupBatchSize ограничивает число строк, блокируемых за один проход.
	cleanupBatchSize = 100
	// deleteTimeout ограничивает компенсирующее удаление после отказа БД.
	deleteTimeout = 10 * time.Second
	// s3OperationTimeout ограничивает одну загрузку, удаление или перечисление
	// объектов. Общий срок создания архива задаётся отдельно.
	s3OperationTimeout = 60 * time.Second
	// ReconcileLockKey — ключ advisory-блокировки, которая сериализует
	// создание артефакта и сверку осиротевших объектов. Значение постоянно:
	// его видят все экземпляры Core API одной базы.
	ReconcileLockKey int64 = 0x46534558504f5254 // "FSEXPORT"
)

// Инженерные пределы экспорта. Это защита процесса и диска, а не продуктовый
// тариф: значения выбраны с запасом для двух участников и локального стека.
const (
	// DefaultCreateTimeout ограничивает сборку, загрузку и запись артефакта.
	DefaultCreateTimeout = 2 * time.Minute
	// DefaultDownloadTimeout ограничивает одну передачу архива клиенту.
	DefaultDownloadTimeout = 2 * time.Minute
	// DefaultReconcileTimeout ограничивает один проход сверки S3 с PostgreSQL.
	DefaultReconcileTimeout = 2 * time.Minute
	// DefaultCleanupTimeout ограничивает один проход очистки истёкших строк.
	DefaultCleanupTimeout = 2 * time.Minute
	// DefaultMaxConcurrentBuilds ограничивает одновременные сборки ZIP:
	// каждая занимает память, процессор и временный диск.
	DefaultMaxConcurrentBuilds = 2
	// DefaultMaxArchiveBytes ограничивает один файл и итоговый ZIP. Ограничение
	// не даёт одному экспорту исчерпать временный диск.
	DefaultMaxArchiveBytes = 64 << 20
	// CreateAttemptLimit и CreateAttemptWindow ограничивают частоту создания
	// экспорта на аккаунт. Окно скользящее, постоянной блокировки нет.
	CreateAttemptLimit  = 5
	CreateAttemptWindow = 15 * time.Minute
	// MaintenanceInterval — период фоновой очистки и сверки.
	MaintenanceInterval = 15 * time.Minute
)

var (
	// ErrNotFound — токен неизвестен, уже использован, истёк или принадлежит
	// другому аккаунту. Причины наружу не различаются.
	ErrNotFound = errors.New("экспорт не найден или уже использован")
	// ErrUnauthenticated — аккаунт сессии больше не существует.
	ErrUnauthenticated = errors.New("аккаунт не найден")
	// ErrAuthorityExpired — срок полномочий на экспорт закончился.
	ErrAuthorityExpired = errors.New("срок полномочий на экспорт истёк")
	// ErrAuthorityUnknown — срок полномочий не определён; отказ fail-closed.
	ErrAuthorityUnknown = errors.New("срок полномочий на экспорт не определён")
	// ErrUnavailable — отказ PostgreSQL или хранилища без секретов в тексте.
	ErrUnavailable = errors.New("экспорт временно недоступен")
	// ErrBusy — исчерпан предел одновременных сборок.
	ErrBusy = errors.New("слишком много одновременных экспортов")
	// ErrTooLarge — архив превысил инженерный предел размера.
	ErrTooLarge = errors.New("экспорт превышает допустимый размер")
)

// Options — пределы выполнения экспорта. Нулевые значения заменяются
// значениями по умолчанию, поэтому вызывающая сторона задаёт только отличие.
// ObjectKeyPrefix существует для изоляции тестовых схем в общем бакете;
// production-сборка использует exports/.
type Options struct {
	CreateTimeout       time.Duration
	DownloadTimeout     time.Duration
	ReconcileTimeout    time.Duration
	CleanupTimeout      time.Duration
	S3OperationTimeout  time.Duration
	MaxConcurrentBuilds int
	MaxArchiveBytes     int64
	ObjectKeyPrefix     string
}

// DefaultOptions возвращает пределы, принятые для локального этапа 2.
func DefaultOptions() Options {
	return Options{
		CreateTimeout:       DefaultCreateTimeout,
		DownloadTimeout:     DefaultDownloadTimeout,
		ReconcileTimeout:    DefaultReconcileTimeout,
		CleanupTimeout:      DefaultCleanupTimeout,
		S3OperationTimeout:  s3OperationTimeout,
		MaxConcurrentBuilds: DefaultMaxConcurrentBuilds,
		MaxArchiveBytes:     DefaultMaxArchiveBytes,
		ObjectKeyPrefix:     objectKeyPrefix,
	}
}

func (o Options) normalized() Options {
	defaults := DefaultOptions()
	if o.CreateTimeout <= 0 {
		o.CreateTimeout = defaults.CreateTimeout
	}
	if o.DownloadTimeout <= 0 {
		o.DownloadTimeout = defaults.DownloadTimeout
	}
	if o.ReconcileTimeout <= 0 {
		o.ReconcileTimeout = defaults.ReconcileTimeout
	}
	if o.CleanupTimeout <= 0 {
		o.CleanupTimeout = defaults.CleanupTimeout
	}
	if o.S3OperationTimeout <= 0 {
		o.S3OperationTimeout = defaults.S3OperationTimeout
	}
	if o.MaxConcurrentBuilds <= 0 {
		o.MaxConcurrentBuilds = defaults.MaxConcurrentBuilds
	}
	if o.MaxArchiveBytes <= 0 {
		o.MaxArchiveBytes = defaults.MaxArchiveBytes
	}
	if o.ObjectKeyPrefix == "" {
		o.ObjectKeyPrefix = defaults.ObjectKeyPrefix
	}
	if !strings.HasSuffix(o.ObjectKeyPrefix, "/") {
		o.ObjectKeyPrefix += "/"
	}
	return o
}

// ObjectStore — минимальный контракт хранилища объектов. Production-клиент
// storage.Client реализует его без адаптера.
type ObjectStore interface {
	PutObject(ctx context.Context, key string, body io.Reader, size int64, contentType string) error
	GetObject(ctx context.Context, key string) (storage.Object, error)
	DeleteObject(ctx context.Context, key string) error
	ListObjects(ctx context.Context, prefix string) ([]storage.ObjectInfo, error)
}

// Created — результат создания артефакта. Token возвращается один раз.
type Created struct {
	Token     string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Download — открытый объект артефакта. Body закрывает HTTP-слой.
type Download struct {
	Body io.ReadCloser
	Size int64
}

// Service создаёт, выдаёт и очищает артефакты экспорта.
type Service struct {
	pool    *pgxpool.Pool
	objects ObjectStore
	now     func() time.Time
	options Options
	builds  chan struct{}
}

// New создаёт сервис с системными часами.
func New(pool *pgxpool.Pool, objects ObjectStore) *Service {
	return NewWithClock(pool, objects, time.Now)
}

// NewWithClock создаёт сервис с заданными часами: TTL и границы полномочий
// проверяются контролируемо, без реального ожидания.
func NewWithClock(pool *pgxpool.Pool, objects ObjectStore, now func() time.Time) *Service {
	return NewWithOptions(pool, objects, now, DefaultOptions())
}

// NewWithOptions создаёт сервис с явными пределами выполнения. Options с
// нулевыми полями дополняются значениями по умолчанию.
func NewWithOptions(pool *pgxpool.Pool, objects ObjectStore, now func() time.Time,
	options Options,
) *Service {
	if now == nil {
		now = time.Now
	}
	options = options.normalized()
	return &Service{
		pool:    pool,
		objects: objects,
		now:     now,
		options: options,
		builds:  make(chan struct{}, options.MaxConcurrentBuilds),
	}
}

// Now возвращает текущее время сервиса в UTC с точностью PostgreSQL.
func (s *Service) Now() time.Time {
	return s.now().UTC().Truncate(time.Microsecond)
}

// DownloadTimeout — срок одной передачи архива клиенту. HTTP-слой
// использует его, чтобы контекст покрывал и чтение тела объекта.
func (s *Service) DownloadTimeout() time.Duration {
	return s.options.DownloadTimeout
}

// acquireBuild занимает место сборки без ожидания: переполнение предела
// должно давать быстрый предсказуемый отказ, а не очередь запросов.
func (s *Service) acquireBuild() bool {
	select {
	case s.builds <- struct{}{}:
		return true
	default:
		return false
	}
}

func (s *Service) releaseBuild() {
	<-s.builds
}

// Create собирает архив текущего состояния аккаунта, загружает его в приватный
// S3-ключ и записывает артефакт в PostgreSQL. Запись БД выполняется только
// после успешной загрузки; при её отказе объект удаляется компенсирующе.
//
// Загрузка и INSERT выполняются под одной advisory-блокировкой с фоновой
// сверкой S3: сверка не может увидеть объект, который ещё не получил строку,
// и удалить его до INSERT. Блокировка транзакционная, поэтому падение процесса
// освобождает её вместе с соединением.
func (s *Service) Create(ctx context.Context, accountID string) (Created, error) {
	if s.pool == nil || s.objects == nil {
		return Created{}, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, s.options.CreateTimeout)
	defer cancel()

	if !s.acquireBuild() {
		return Created{}, ErrBusy
	}
	defer s.releaseBuild()

	value, err := s.loadSnapshot(ctx, accountID)
	if err != nil {
		return Created{}, err
	}

	now := s.Now()
	expiresAt, err := authorityExpiry(value, now)
	if err != nil {
		return Created{}, err
	}

	token, err := newToken()
	if err != nil {
		return Created{}, fmt.Errorf("%w: токен не создан", ErrUnavailable)
	}
	key, err := newObjectKey(accountID, s.options.ObjectKeyPrefix)
	if err != nil {
		return Created{}, fmt.Errorf("%w: ключ объекта не создан", ErrUnavailable)
	}

	dir, err := os.MkdirTemp("", "familyspace-export-")
	if err != nil {
		return Created{}, fmt.Errorf("%w: временный каталог не создан", ErrUnavailable)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	built, err := buildArchiveWithLimit(dir, value, now, s.options.MaxArchiveBytes)
	if err != nil {
		if errors.Is(err, errArchiveTooLarge) {
			return Created{}, ErrTooLarge
		}
		return Created{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	file, err := os.Open(built.path)
	if err != nil {
		return Created{}, fmt.Errorf("%w: архив не открыт", ErrUnavailable)
	}
	defer func() { _ = file.Close() }()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Created{}, dbUnavailable(err)
	}
	defer rollback(tx)

	if err := lockForReconcile(ctx, tx); err != nil {
		return Created{}, dbUnavailable(err)
	}

	putCtx, putCancel := context.WithTimeout(ctx, s.options.S3OperationTimeout)
	putErr := s.objects.PutObject(putCtx, key, file, built.size, contentTypeZIP)
	putCancel()
	if putErr != nil {
		return Created{}, fmt.Errorf("%w: %v", ErrUnavailable, putErr)
	}

	sum := sha256.Sum256([]byte(token))
	_, err = tx.Exec(ctx, `
		INSERT INTO export_artifacts
			(account_id, token_hash, object_key, created_at, expires_at, state)
		VALUES ($1, $2, $3, $4, $5, 'ready')`,
		accountID, sum[:], key, now, expiresAt,
	)
	if err != nil {
		s.compensate(key)
		return Created{}, dbUnavailable(err)
	}

	// Неудачный COMMIT может означать и откат, и уже зафиксированную строку.
	// Компенсирующее удаление здесь запрещено: оно уничтожило бы объект
	// действительного артефакта. Осиротевший объект уберёт сверка, а строка без
	// объекта не выдаётся клиенту.
	if err := tx.Commit(ctx); err != nil {
		return Created{}, dbUnavailable(err)
	}

	return Created{Token: token, CreatedAt: now, ExpiresAt: expiresAt}, nil
}

// lockForReconcile берёт транзакционную advisory-блокировку сверки. Она
// сериализует создание артефакта с ReconcileOrphans.
func lockForReconcile(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, ReconcileLockKey)
	return err
}

func rollback(tx pgx.Tx) {
	ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
	defer cancel()
	_ = tx.Rollback(ctx)
}

// Redeem погашает токен и открывает объект. Токен принадлежит только
// указанному аккаунту: чужой аккаунт не отличает существующий токен от
// неизвестного. При отказе хранилища токен уже израсходован — это принятая
// семантика одноразовости, зафиксированная в README и design.
//
// Срок передачи задаёт вызывающая сторона: контекст должен покрывать и чтение
// тела объекта, иначе клиент получит обрыв вместо архива.
func (s *Service) Redeem(ctx context.Context, accountID, token string) (Download, error) {
	if s.pool == nil || s.objects == nil {
		return Download{}, ErrUnavailable
	}
	hash, err := tokenHash(token)
	if err != nil {
		return Download{}, ErrNotFound
	}
	now := s.Now()

	var key string
	err = s.pool.QueryRow(ctx, `
		UPDATE export_artifacts
		SET state = 'downloaded', downloaded_at = $3
		WHERE token_hash = $1
		  AND account_id = $2
		  AND state = 'ready'
		  AND expires_at > $3
		RETURNING object_key`,
		hash, accountID, now,
	).Scan(&key)
	if errors.Is(err, pgx.ErrNoRows) {
		return Download{}, ErrNotFound
	}
	if err != nil {
		return Download{}, dbUnavailable(err)
	}

	object, err := s.objects.GetObject(ctx, key)
	if err != nil {
		return Download{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	return Download{Body: object.Body, Size: object.Size}, nil
}

// Cleanup удаляет объекты истёкших артефактов и переводит строки в expired.
// Строки блокируются по одной пачке через FOR UPDATE SKIP LOCKED, поэтому
// несколько экземпляров не обрабатывают один объект дважды. Отсутствующий
// объект считается успешно очищенным; повтор после сбоя безопасен.
func (s *Service) Cleanup(ctx context.Context) (int, error) {
	if s.pool == nil || s.objects == nil {
		return 0, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, s.options.CleanupTimeout)
	defer cancel()
	now := s.Now()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, dbUnavailable(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx, `
		SELECT id::text, object_key
		FROM export_artifacts
		WHERE expires_at <= $1 AND state IN ('ready', 'downloaded')
		ORDER BY expires_at, id
		FOR UPDATE SKIP LOCKED
		LIMIT $2`,
		now, cleanupBatchSize,
	)
	if err != nil {
		return 0, dbUnavailable(err)
	}

	type dueArtifact struct {
		id  string
		key string
	}
	items := make([]dueArtifact, 0, cleanupBatchSize)
	for rows.Next() {
		var item dueArtifact
		if err := rows.Scan(&item.id, &item.key); err != nil {
			rows.Close()
			return 0, dbUnavailable(err)
		}
		items = append(items, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, dbUnavailable(err)
	}

	cleaned := 0
	var cleanupErr error
	for _, item := range items {
		deleteCtx, deleteCancel := context.WithTimeout(ctx, s.options.S3OperationTimeout)
		err := s.objects.DeleteObject(deleteCtx, item.key)
		deleteCancel()
		if err != nil {
			if cleanupErr == nil {
				cleanupErr = err
			}
			continue
		}
		if _, err := tx.Exec(ctx,
			`UPDATE export_artifacts SET state = 'expired' WHERE id = $1`, item.id,
		); err != nil {
			return 0, dbUnavailable(err)
		}
		cleaned++
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, dbUnavailable(err)
	}
	if cleanupErr != nil {
		return cleaned, fmt.Errorf("%w: %v", ErrUnavailable, cleanupErr)
	}
	return cleaned, nil
}

// ReconcileOrphans сверяет приватный префикс exports/ с PostgreSQL и удаляет
// объекты, для которых нет строки артефакта. Это восстановление после падения
// между успешным PutObject и INSERT, а также после неудачного компенсирующего
// удаления.
//
// Сверка и Create используют одну транзакционную advisory-блокировку:
// незавершённая загрузка не может быть удалена, потому что её создатель ещё
// держит блокировку, а сверка не начинается. Фиксированный grace period не
// нужен и не используется: защита основана на взаимном исключении, а не на
// предположении о длительности операции.
//
// Объект с любой строкой export_artifacts сохраняется независимо от state.
// Объекты вне exports/ не перечисляются. Отсутствующий при удалении объект
// считается успехом. Отказ S3 возвращается как ошибка: следующий проход
// повторит очистку, ничего не потеряв.
func (s *Service) ReconcileOrphans(ctx context.Context) (int, error) {
	if s.pool == nil || s.objects == nil {
		return 0, ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, s.options.ReconcileTimeout)
	defer cancel()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, dbUnavailable(err)
	}
	defer rollback(tx)

	var acquired bool
	if err := tx.QueryRow(ctx,
		`SELECT pg_try_advisory_xact_lock($1)`, ReconcileLockKey,
	).Scan(&acquired); err != nil {
		return 0, dbUnavailable(err)
	}
	if !acquired {
		// Создание или другая сверка уже работают. Пропуск безопасен:
		// следующий проход увидит завершённое состояние.
		return 0, nil
	}

	listCtx, listCancel := context.WithTimeout(ctx, s.options.S3OperationTimeout)
	listed, err := s.objects.ListObjects(listCtx, s.options.ObjectKeyPrefix)
	listCancel()
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}

	known := make(map[string]struct{}, len(listed))
	rows, err := tx.Query(ctx, `SELECT object_key FROM export_artifacts`)
	if err != nil {
		return 0, dbUnavailable(err)
	}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return 0, dbUnavailable(err)
		}
		known[key] = struct{}{}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, dbUnavailable(err)
	}

	removed := 0
	var firstErr error
	for _, object := range listed {
		if !strings.HasPrefix(object.Key, s.options.ObjectKeyPrefix) {
			continue
		}
		if _, ok := known[object.Key]; ok {
			continue
		}
		deleteCtx, deleteCancel := context.WithTimeout(ctx, s.options.S3OperationTimeout)
		err := s.objects.DeleteObject(deleteCtx, object.Key)
		deleteCancel()
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		removed++
	}
	if firstErr != nil {
		return removed, fmt.Errorf("%w: %v", ErrUnavailable, firstErr)
	}
	return removed, nil
}

// compensate удаляет загруженный объект, если запись артефакта не состоялась.
// Ошибка удаления не меняет ответ: строка в БД не появилась, а осиротевший
// объект не выдаётся клиенту и будет вне учёта до отдельной сверки.
func (s *Service) compensate(key string) {
	ctx, cancel := context.WithTimeout(context.Background(), deleteTimeout)
	defer cancel()
	_ = s.objects.DeleteObject(ctx, key)
}

func authorityExpiry(value snapshot, now time.Time) (time.Time, error) {
	expiresAt := now.Add(Lifetime)
	limits := make([]time.Time, 0, 3)

	if value.Account.State == "pending_deletion" {
		if value.Account.PurgeDueAt == nil {
			return time.Time{}, ErrAuthorityUnknown
		}
		limits = append(limits, *value.Account.PurgeDueAt)
	}
	if value.Membership != nil {
		if value.Membership.PurgeDueAt != nil {
			limits = append(limits, *value.Membership.PurgeDueAt)
		}
		if value.Membership.State == "active" {
			if value.Space == nil {
				return time.Time{}, ErrAuthorityUnknown
			}
			switch value.Space.State {
			case "active":
			case "pending_deletion":
				switch {
				case value.Space.PurgeEffectiveAt != nil:
					limits = append(limits, *value.Space.PurgeEffectiveAt)
				case value.Space.PurgeNotBefore != nil:
					limits = append(limits, *value.Space.PurgeNotBefore)
				default:
					return time.Time{}, ErrAuthorityUnknown
				}
			case "purging", "purged":
				// В этих состояниях полномочия пространства уже истекли:
				// личный экспорт не должен переживать начало очистки.
				return time.Time{}, ErrAuthorityExpired
			default:
				// Неизвестное состояние не даёт определить срок: fail-closed.
				return time.Time{}, ErrAuthorityUnknown
			}
		} else if value.Membership.PurgeDueAt == nil {
			// Завершённое членство обязано иметь срок очистки; его отсутствие
			// не должно превращаться в 24 часа по умолчанию.
			return time.Time{}, ErrAuthorityUnknown
		}
	}
	for _, limit := range limits {
		if limit.Before(expiresAt) {
			expiresAt = limit
		}
	}

	expiresAt = expiresAt.UTC().Truncate(time.Microsecond)
	if !expiresAt.After(now) {
		return time.Time{}, ErrAuthorityExpired
	}
	return expiresAt, nil
}

func newToken() (string, error) {
	buffer := make([]byte, tokenBytes)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buffer), nil
}

func tokenHash(token string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(raw) != tokenBytes {
		return nil, ErrNotFound
	}
	sum := sha256.Sum256([]byte(token))
	return sum[:], nil
}

func newObjectKey(accountID, prefix string) (string, error) {
	buffer := make([]byte, 16)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return prefix + accountID + "/" + hex.EncodeToString(buffer), nil
}

func dbUnavailable(err error) error {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return fmt.Errorf("%w: код %s", ErrUnavailable, pgErr.Code)
	}
	return ErrUnavailable
}

var _ ObjectStore = (*storage.Client)(nil)
