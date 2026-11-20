//go:build integration

package integration

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type concurrentOutcome struct {
	err error
}

// runConcurrentInserts запускает count независимых соединений PostgreSQL.
// Каждое соединение открывает транзакцию, ждёт общего старта, выполняет свой
// оператор и фиксирует транзакцию. Синхронизация гарантирует, что операции
// действительно конкурируют, а не выполняются последовательно.
func runConcurrentInserts(t *testing.T, ctx context.Context, dsn string, count int,
	statement func(index int) (string, []any)) []concurrentOutcome {
	t.Helper()

	results := make([]concurrentOutcome, count)
	var ready sync.WaitGroup
	ready.Add(count)
	gate := make(chan struct{})
	var done sync.WaitGroup
	done.Add(count)

	for index := 0; index < count; index++ {
		go func(index int) {
			defer done.Done()

			conn, err := pgx.Connect(ctx, dsn)
			if err != nil {
				results[index] = concurrentOutcome{err: err}
				ready.Done()
				<-gate
				return
			}
			defer func() {
				closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = conn.Close(closeCtx)
			}()

			tx, err := conn.Begin(ctx)
			if err != nil {
				results[index] = concurrentOutcome{err: err}
				ready.Done()
				<-gate
				return
			}

			ready.Done()
			<-gate

			sql, args := statement(index)
			if _, err := tx.Exec(ctx, sql, args...); err != nil {
				_ = tx.Rollback(ctx)
				results[index] = concurrentOutcome{err: err}
				return
			}
			results[index] = concurrentOutcome{err: tx.Commit(ctx)}
		}(index)
	}

	ready.Wait()
	close(gate)
	done.Wait()
	return results
}

// assertExactlyOneSuccess требует ровно одну успешную транзакцию, а остальные
// отказы — только от ожидаемого ограничения PostgreSQL.
func assertExactlyOneSuccess(t *testing.T, results []concurrentOutcome, constraint, label string) {
	t.Helper()

	successes := 0
	violations := 0
	for index, result := range results {
		if result.err == nil {
			successes++
			continue
		}
		var pgErr *pgconn.PgError
		if !errors.As(result.err, &pgErr) {
			t.Fatalf("%s: операция %d завершилась не ошибкой PostgreSQL: %v", label, index+1, result.err)
		}
		if pgErr.Code != sqlStateUniqueViolation || pgErr.ConstraintName != constraint {
			t.Fatalf("%s: операция %d отклонена SQLSTATE %s (%s), ожидался %s %s",
				label, index+1, pgErr.Code, pgErr.ConstraintName, sqlStateUniqueViolation, constraint)
		}
		violations++
	}

	if successes != 1 {
		t.Fatalf("%s: успешных транзакций %d, ожидалась ровно 1", label, successes)
	}
	if violations != len(results)-1 {
		t.Fatalf("%s: отказов по ограничению %d, ожидалось %d", label, violations, len(results)-1)
	}
}

// TestConcurrentActiveSpaceInsert проверяет, что две конкурентные вставки
// действующего пространства дают ровно одну успешную транзакцию.
func TestConcurrentActiveSpaceInsert(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	results := runConcurrentInserts(t, ctx, schema.dsn, 2, func(int) (string, []any) {
		return `INSERT INTO spaces (state) VALUES ('active')`, nil
	})
	assertExactlyOneSuccess(t, results, "spaces_one_active_key", "конкурентные пространства")

	if got := countRows(t, ctx, schema.conn, `SELECT count(*) FROM spaces`); got != 1 {
		t.Fatalf("после конкурентного создания пространств %d, ожидалось 1", got)
	}
}

// TestConcurrentSlotOccupation проверяет, что два запроса на свободный слот 2
// оставляют ровно одно активное членство.
func TestConcurrentSlotOccupation(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	space := insertSpace(t, ctx, schema.conn, "active")
	first := insertAccount(t, ctx, schema.conn, "slot-owner")
	insertActiveMembership(t, ctx, schema.conn, space, first, 1)
	candidates := []string{
		insertAccount(t, ctx, schema.conn, "slot-candidate-one"),
		insertAccount(t, ctx, schema.conn, "slot-candidate-two"),
	}

	results := runConcurrentInserts(t, ctx, schema.dsn, 2, func(index int) (string, []any) {
		return `INSERT INTO memberships (space_id, account_id, slot, state, author_alias)
		        VALUES ($1, $2, 2, 'active', 'Участник 2')`, []any{space, candidates[index]}
	})
	assertExactlyOneSuccess(t, results, "memberships_space_slot_active_key", "конкурентное занятие слота 2")

	if got := countRows(t, ctx, schema.conn,
		`SELECT count(*) FROM memberships WHERE space_id = $1 AND slot = 2 AND state = 'active'`, space); got != 1 {
		t.Fatalf("активных членств в слоте 2: %d, ожидалось 1", got)
	}
	if got := countRows(t, ctx, schema.conn,
		`SELECT count(*) FROM memberships WHERE space_id = $1 AND state = 'active'`, space); got != 2 {
		t.Fatalf("активных членств пространства: %d, ожидалось 2", got)
	}
}

// TestConcurrentAccountMembership проверяет, что один аккаунт не получает два
// активных членства даже при одновременных вставках в разные слоты.
func TestConcurrentAccountMembership(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	space := insertSpace(t, ctx, schema.conn, "active")
	account := insertAccount(t, ctx, schema.conn, "double-membership")

	results := runConcurrentInserts(t, ctx, schema.dsn, 2, func(index int) (string, []any) {
		return `INSERT INTO memberships (space_id, account_id, slot, state, author_alias)
		        VALUES ($1, $2, $3, 'active', $4)`,
			[]any{space, account, index + 1, authorAlias(index + 1)}
	})
	assertExactlyOneSuccess(t, results, "memberships_account_active_key", "конкурентные членства аккаунта")

	if got := countRows(t, ctx, schema.conn,
		`SELECT count(*) FROM memberships WHERE account_id = $1 AND state = 'active'`, account); got != 1 {
		t.Fatalf("активных членств аккаунта: %d, ожидалось 1", got)
	}
}

// TestConcurrentActiveInvitationInsert проверяет единственное активное
// приглашение при одновременном создании.
func TestConcurrentActiveInvitationInsert(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	space := insertSpace(t, ctx, schema.conn, "active")

	results := runConcurrentInserts(t, ctx, schema.dsn, 2, func(index int) (string, []any) {
		return `INSERT INTO invitations (space_id, token_hash, expires_at, state)
		        VALUES ($1, $2, now() + interval '48 hours', 'active')`,
			[]any{space, hashOf(fmt.Sprintf("concurrent-invitation-%d", index))}
	})
	assertExactlyOneSuccess(t, results, "invitations_space_active_key", "конкурентные приглашения")

	if got := countRows(t, ctx, schema.conn,
		`SELECT count(*) FROM invitations WHERE space_id = $1 AND state = 'active'`, space); got != 1 {
		t.Fatalf("активных приглашений: %d, ожидалось 1", got)
	}
}

// TestConcurrentPendingTransferInsert проверяет единственную pending-передачу
// владения при одновременной инициации.
func TestConcurrentPendingTransferInsert(t *testing.T) {
	schema := newMigratedSchema(t)
	ctx := testContext(t)

	space, fromMembership := insertSpaceWithOwner(t, ctx, schema.conn, "concurrent-transfer-owner")
	participant := insertAccount(t, ctx, schema.conn, "concurrent-transfer-participant")
	toMembership := insertActiveMembership(t, ctx, schema.conn, space, participant, 2)

	results := runConcurrentInserts(t, ctx, schema.dsn, 2, func(int) (string, []any) {
		return `INSERT INTO ownership_transfers (space_id, from_membership_id, to_membership_id, expires_at, state)
		        VALUES ($1, $2, $3, now() + interval '24 hours', 'pending')`,
			[]any{space, fromMembership, toMembership}
	})
	assertExactlyOneSuccess(t, results, "ownership_transfers_space_pending_key", "конкурентные передачи владения")

	if got := countRows(t, ctx, schema.conn,
		`SELECT count(*) FROM ownership_transfers WHERE space_id = $1 AND state = 'pending'`, space); got != 1 {
		t.Fatalf("pending-передач: %d, ожидалась 1", got)
	}
}
