// Package database открывает пул соединений Core API с PostgreSQL и проверяет
// его доступность для /readyz и /v1/status.
package database

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// checkTimeout ограничивает одну проверку готовности: недоступная база не
// должна задерживать ответ /readyz дольше этого срока.
const checkTimeout = 2 * time.Second

// ErrUnavailable — единственное описание отказа, попадающее в ответ и журнал.
// Адрес, роль, имя базы и строка подключения наружу не выводятся.
var ErrUnavailable = errors.New("PostgreSQL недоступен")

// DB — пул соединений с базой Core API.
type DB struct {
	pool *pgxpool.Pool
}

// Open создаёт пул соединений. Соединение устанавливается при первой проверке:
// недоступная на старте база не мешает сервису подняться, а отражается в
// состоянии готовности.
func Open(dsn string) (*DB, error) {
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		// Ошибка разбора строки подключения может содержать её значение,
		// поэтому она заменяется сообщением с именем параметра.
		return nil, errors.New("CORE_DATABASE_DSN не может быть использован для подключения к PostgreSQL")
	}
	return &DB{pool: pool}, nil
}

// Check выполняет реальный запрос к базе в пределах checkTimeout.
func (db *DB) Check(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	var result int
	if err := db.pool.QueryRow(ctx, "SELECT 1").Scan(&result); err != nil {
		return ErrUnavailable
	}
	return nil
}

// Close освобождает соединения пула; вызывается при завершении сервиса.
func (db *DB) Close() {
	db.pool.Close()
}

// Pool отдаёт пул доменным пакетам, которым нужны транзакции. Соединение
// по-прежнему открывается при первом запросе, а не при создании пула.
func (db *DB) Pool() *pgxpool.Pool {
	return db.pool
}
