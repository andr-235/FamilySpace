// Package integration содержит интеграционные тесты Core API против реальной
// PostgreSQL. Тесты отделены build tag `integration` и не входят в обычный
// `go test ./...`; запуск — `go test -tags=integration ./...` или
// `docker compose run --rm core-integration-test`.
package integration
