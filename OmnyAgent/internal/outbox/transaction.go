package outbox

import (
	"context"
	"database/sql"
)

// database/sql can discard the pinned connection on asynchronous rollback.
// Keep rollback with the caller under the store lock. Every statement still
// uses the caller's context, and cancellation is checked again before commit.
func beginWrite(ctx context.Context, conn *sql.Conn) (*sql.Tx, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return conn.BeginTx(context.WithoutCancel(ctx), nil)
}

func commitWrite(ctx context.Context, tx *sql.Tx) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return tx.Commit()
}
