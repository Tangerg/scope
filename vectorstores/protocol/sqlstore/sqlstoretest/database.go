package sqlstoretest

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
)

// Statement is a statement that an adapter sent, with its whitespace collapsed.
type Statement struct {
	SQL  string
	Args []any
}

// Database is a SQL driver that records what an adapter sends and answers with
// the functions of a test.
type Database struct {
	Query func(Statement) ([][]driver.Value, error)
	// Exec returns the number of rows that a statement affects. If it is nil,
	// every statement affects one row.
	Exec                       func(Statement) (int64, error)
	CommitError, RollbackError error

	Sent         []Statement
	Transactions []sql.TxOptions
	Commits      int
	Rollbacks    int
	// OpenReads counts the cursors and prepared statements that are not closed.
	OpenReads int
}

// Open returns a handle that is closed with the test.
func (d *Database) Open(t *testing.T) *sql.DB {
	t.Helper()
	db := sql.OpenDB(d)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return db
}

// Take returns the SQL sent since the last call.
func (d *Database) Take() []string {
	statements := make([]string, len(d.Sent))
	for index, statement := range d.Sent {
		statements[index] = statement.SQL
	}
	d.Sent = nil
	return statements
}

func (d *Database) Connect(context.Context) (driver.Conn, error) { return connection{d}, nil }

func (d *Database) Driver() driver.Driver { return nil }

func (d *Database) send(query string, args []driver.NamedValue) Statement {
	statement := Statement{SQL: strings.Join(strings.Fields(query), " ")}
	for _, arg := range args {
		statement.Args = append(statement.Args, arg.Value)
	}
	d.Sent = append(d.Sent, statement)
	return statement
}

func (d *Database) execute(query string, args []driver.NamedValue) (driver.Result, error) {
	statement := d.send(query, args)
	if d.Exec == nil {
		return driver.RowsAffected(1), nil
	}
	affected, err := d.Exec(statement)
	return driver.RowsAffected(affected), err
}

type connection struct{ database *Database }

func (c connection) Close() error { return nil }

func (c connection) Begin() (driver.Tx, error) {
	return nil, errors.New("sqlstoretest: transactions begin with options")
}

func (c connection) BeginTx(_ context.Context, options driver.TxOptions) (driver.Tx, error) {
	c.database.Transactions = append(c.database.Transactions, sql.TxOptions{Isolation: sql.IsolationLevel(options.Isolation), ReadOnly: options.ReadOnly})
	return transaction(c), nil
}

func (c connection) Prepare(query string) (driver.Stmt, error) {
	c.database.OpenReads++
	return prepared{connection: c, query: query}, nil
}

func (c connection) CheckNamedValue(*driver.NamedValue) error { return nil }

func (c connection) QueryContext(_ context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	values, err := c.database.Query(c.database.send(query, args))
	if err != nil {
		return nil, err
	}
	c.database.OpenReads++
	result := &rows{database: c.database, values: values}
	if len(values) > 0 {
		result.columns = make([]string, len(values[0]))
	}
	return result, nil
}

func (c connection) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	return c.database.execute(query, args)
}

type transaction struct{ database *Database }

func (t transaction) Commit() error {
	t.database.Commits++
	return t.database.CommitError
}

func (t transaction) Rollback() error {
	t.database.Rollbacks++
	return t.database.RollbackError
}

type prepared struct {
	connection connection
	query      string
}

func (p prepared) Close() error {
	p.connection.database.OpenReads--
	return nil
}

func (p prepared) NumInput() int { return -1 }

func (p prepared) Exec([]driver.Value) (driver.Result, error) {
	return nil, errors.New("sqlstoretest: statements execute with a context")
}

func (p prepared) Query([]driver.Value) (driver.Rows, error) {
	return nil, errors.New("sqlstoretest: a prepared statement only writes")
}

func (p prepared) CheckNamedValue(*driver.NamedValue) error { return nil }

func (p prepared) ExecContext(_ context.Context, args []driver.NamedValue) (driver.Result, error) {
	return p.connection.database.execute(p.query, args)
}

type rows struct {
	database *Database
	columns  []string
	values   [][]driver.Value
}

func (r *rows) Columns() []string { return r.columns }

func (r *rows) Close() error {
	r.database.OpenReads--
	return nil
}

func (r *rows) Next(destination []driver.Value) error {
	if len(r.values) == 0 {
		return io.EOF
	}
	copy(destination, r.values[0])
	r.values = r.values[1:]
	return nil
}
