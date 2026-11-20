// Package integration содержит интеграционные тесты Chat против реальной
// PostgreSQL из Docker Compose. Тесты отделены build tag `integration` и не
// входят в обычный `go test ./...`; запуск —
// `docker compose run --rm chat-integration-test`.
package integration
