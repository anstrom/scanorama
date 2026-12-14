package db

import (
	"database/sql"
	"errors"
	"log/slog"
)

// rollbacker is satisfied by *sql.Tx and *sqlx.Tx.
type rollbacker interface {
	Rollback() error
}

// rollbackTx rolls back tx and logs any failure. It is meant to be deferred
// right after a transaction begins: once the transaction has been committed,
// Rollback returns sql.ErrTxDone, which is expected and not logged.
func rollbackTx(tx rollbacker) {
	if err := tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		slog.Warn("error rolling back transaction", "error", err)
	}
}
