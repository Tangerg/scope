package sqlstore_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"testing"

	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

type txConnection struct {
	connection
	begins, deletes, commits, rollbacks       int
	beginErr, execErr, commitErr, rollbackErr error
	options                                   driver.TxOptions
}

func (c *txConnection) BeginTx(_ context.Context, options driver.TxOptions) (driver.Tx, error) {
	c.begins++
	c.options = options
	return c, c.beginErr
}

func (c *txConnection) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	c.deletes++
	return driver.RowsAffected(1), c.execErr
}

func (c *txConnection) Commit() error   { c.commits++; return c.commitErr }
func (c *txConnection) Rollback() error { c.rollbacks++; return c.rollbackErr }

func TestTransactionCommitsOnlyAfterNormalSuccess(t *testing.T) {
	failure := errors.New("native failure")
	cleanupFailure := errors.New("rollback failed")
	for _, test := range []struct {
		name                        string
		conn                        txConnection
		deletes, commits, rollbacks int
		wantErr                     error
	}{
		{name: "success", deletes: 1, commits: 1},
		{name: "begin failure", conn: txConnection{beginErr: failure}, wantErr: failure},
		{name: "admission failure", rollbacks: 1, wantErr: failure},
		{name: "delete failure", conn: txConnection{execErr: failure}, deletes: 1, rollbacks: 1, wantErr: failure},
		{name: "panic after delete", deletes: 1, rollbacks: 1},
		{name: "commit failure", conn: txConnection{commitErr: failure}, deletes: 1, commits: 1, wantErr: failure},
		{name: "cleanup failure", conn: txConnection{execErr: failure, rollbackErr: cleanupFailure}, deletes: 1, rollbacks: 1, wantErr: failure},
	} {
		t.Run(test.name, func(t *testing.T) {
			c := &test.conn
			db := sql.OpenDB(connector{conn: c})
			t.Cleanup(func() { _ = db.Close() })
			var recovered any
			var wantPanic any
			if test.name == "panic after delete" {
				wantPanic = &struct{ message string }{"native panic"}
			}
			var err error
			func() {
				defer func() { recovered = recover() }()
				err = sqlstore.WithTransaction(t.Context(), db, &sql.TxOptions{Isolation: sql.LevelSerializable}, func(tx *sql.Tx) error {
					if test.name == "admission failure" {
						return failure
					}
					_, execErr := tx.ExecContext(t.Context(), "DELETE FROM documents")
					if wantPanic != nil {
						panic(wantPanic)
					}
					return execErr
				})
			}()
			if recovered != wantPanic {
				t.Fatalf("unexpected panic %v", recovered)
			}
			if !errors.Is(err, test.wantErr) || c.rollbackErr != nil && !errors.Is(err, c.rollbackErr) {
				t.Fatalf("transaction failure %v lost its cause", err)
			}
			if c.options.Isolation != driver.IsolationLevel(sql.LevelSerializable) || c.begins != 1 || c.deletes != test.deletes || c.commits != test.commits || c.rollbacks != test.rollbacks {
				t.Fatalf("transaction outcome %+v", c)
			}
		})
	}
}
