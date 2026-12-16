// Package sqltx publishes database changes after successful SQL transactions.
package sqltx

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Cyenoch/mygostack/db"
)

// Tx owns commit and rollback. Use the supplied transaction for all queries
// in fn. Panics propagate after rollback, joined with any rollback error.
// Key types are reserved before commit and stay bound even if commit fails.
func Tx(ctx context.Context, sqlDB *sql.DB, hub *db.Hub, fn func(*sql.Tx, *db.Changes) error) (err error) {
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		rb := tx.Rollback()
		if rb == nil || errors.Is(rb, sql.ErrTxDone) {
			return
		}
		rb = fmt.Errorf("sqltx: rollback: %w", rb)
		if p := recover(); p != nil {
			cause, ok := p.(error)
			if !ok {
				cause = fmt.Errorf("sqltx: panic: %v", p)
			}
			panic(errors.Join(cause, rb))
		}
		err = errors.Join(err, rb)
	}()
	var changes db.Changes
	if err = fn(tx, &changes); err != nil {
		return err
	}
	if err = hub.BindKeys(&changes); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	hub.Publish(&changes)
	return nil
}
