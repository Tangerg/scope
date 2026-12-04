package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// WithTransaction commits only after work returns successfully. Failure and
// panic both release the transaction. An independent rollback error stays
// observable alongside the operation's error.
func WithTransaction(ctx context.Context, db *sql.DB, options *sql.TxOptions, work func(*sql.Tx) error) (err error) {
	tx, err := db.BeginTx(ctx, options)
	if err != nil {
		return fmt.Errorf("begin filter transaction: %w", err)
	}
	defer func() {
		if rollback := tx.Rollback(); rollback != nil && !errors.Is(rollback, sql.ErrTxDone) {
			err = errors.Join(err, fmt.Errorf("rollback filter transaction: %w", rollback))
		}
	}()
	if err := work(tx); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit filter transaction: %w", err)
	}
	return nil
}
