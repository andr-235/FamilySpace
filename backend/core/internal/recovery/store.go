package recovery

import (
	"context"

	"github.com/jackc/pgx/v5/pgconn"
)

// Execer — минимальная часть pgx.Tx, нужная для записи набора кодов. Вставка
// всегда выполняется в транзакции вызывающей стороны: при сбое не остаётся
// частично записанного набора.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// InsertCodes записывает ровно один полный набор в уже открытой транзакции.
func InsertCodes(ctx context.Context, db Execer, accountID string, codes []Code) error {
	if len(codes) != CodeCount {
		return ErrCodeSet
	}
	seen := make(map[string]struct{}, CodeCount)
	for _, code := range codes {
		if len(code.canonical) != CodeLength {
			return ErrCodeSet
		}
		if _, exists := seen[code.canonical]; exists {
			return ErrCodeSet
		}
		seen[code.canonical] = struct{}{}
		if _, err := db.Exec(ctx, `
			INSERT INTO recovery_codes (account_id, code_hash, created_at)
			VALUES ($1, $2, now())`,
			accountID, code.Hash(),
		); err != nil {
			return unavailable(err)
		}
	}
	return nil
}

// ReplaceCodes аннулирует прежние коды и записывает новый набор в одной
// транзакции. После успешного COMMIT ни один прежний код не действителен.
func ReplaceCodes(ctx context.Context, db Execer, accountID string, codes []Code) error {
	if _, err := db.Exec(ctx, `DELETE FROM recovery_codes WHERE account_id = $1`, accountID); err != nil {
		return unavailable(err)
	}
	return InsertCodes(ctx, db, accountID, codes)
}
