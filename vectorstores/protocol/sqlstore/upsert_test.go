package sqlstore_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

type connector struct {
	driver.Connector
	conn driver.Conn
}

func (c connector) Connect(context.Context) (driver.Conn, error) { return c.conn, nil }

type connection struct {
	driver.Conn
	stmt       *statement
	prepared   string
	prepareErr error
	rows       driver.Rows
}

func (c *connection) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	return c.rows, nil
}

func (c *connection) Prepare(query string) (driver.Stmt, error) {
	c.prepared = query
	return c.stmt, c.prepareErr
}

func (c *connection) Close() error { return nil }

type statement struct {
	driver.Stmt
	exec   func([]driver.Value) error
	closed bool
}

func (s *statement) NumInput() int { return 4 }
func (s *statement) Close() error  { s.closed = true; return nil }
func (s *statement) Exec(args []driver.Value) (driver.Result, error) {
	return driver.RowsAffected(1), s.exec(args)
}

func TestUpsert(t *testing.T) {
	failure := errors.New("native failure")
	for _, scenario := range []string{"success", "invalid batch", "cancel before admission", "bad last row", "prepare failure", "failed row", "cancel between rows"} {
		t.Run(scenario, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			batch := &vectorstore.Batch{Space: "test"}
			for _, id := range []string{"one", "two", "three"} {
				batch.Records = append(batch.Records, vectorstore.Record{Document: &document.Document{ID: id, Text: id}, Values: []float64{1}})
			}
			var calls []string
			stmt := &statement{exec: func(args []driver.Value) error {
				id := string(args[0].([]byte))
				if !reflect.DeepEqual(args[1:], []driver.Value{id, []byte("null"), "[1]"}) {
					t.Fatalf("unexpected row parameters: %v", args)
				}
				calls = append(calls, id)
				if scenario == "cancel between rows" {
					cancel()
				}
				if scenario == "failed row" && id == "two" {
					return failure
				}
				return nil
			}}
			conn := &connection{stmt: stmt}
			db := sql.OpenDB(connector{conn: conn})
			defer db.Close()
			switch scenario {
			case "invalid batch":
				batch.Space = "other"
			case "cancel before admission":
				cancel()
			case "prepare failure":
				conn.prepareErr = failure
			}
			err := sqlstore.Upsert(ctx, db, "native upsert", "test", batch, func(_ context.Context, r vectorstore.Record) (sqlstore.Values, error) {
				if scenario == "bad last row" && r.Document.ID == "three" {
					return sqlstore.Values{}, failure
				}
				return sqlstore.Values{Content: r.Document.Text, Metadata: []byte("null"), Vector: "[1]"}, nil
			})
			write, partial := errors.AsType[*vectorstore.WriteError](err)
			switch scenario {
			case "failed row", "cancel between rows":
				wantCalls, cause := []string{"one", "two"}, failure
				want := vectorstore.WriteOutcome{Acknowledged: []string{"one"}, Unconfirmed: []string{"two"}, Unattempted: []string{"three"}}
				if scenario == "cancel between rows" {
					wantCalls, cause = []string{"one"}, context.Canceled
					want.Unconfirmed, want.Unattempted = nil, []string{"two", "three"}
				}
				if !partial || !errors.Is(err, cause) || !reflect.DeepEqual(write.Outcome(), want) || !slices.Equal(calls, wantCalls) || !stmt.closed {
					t.Fatalf("write evidence: calls=%v error=%v closed=%v, want %v", calls, err, stmt.closed, want)
				}
			case "success":
				if err != nil || conn.prepared != "native upsert" || !slices.Equal(calls, []string{"one", "two", "three"}) || !stmt.closed {
					t.Fatalf("write: query=%q calls=%v error=%v closed=%v", conn.prepared, calls, err, stmt.closed)
				}
			default:
				cause := failure
				switch scenario {
				case "invalid batch":
					cause = vectorstore.ErrIncompatibleSpace
				case "cancel before admission":
					cause = context.Canceled
				}
				if !errors.Is(err, cause) || partial || len(calls) != 0 || (conn.prepared != "") != (scenario == "prepare failure") {
					t.Fatalf("admission: query=%q calls=%v error=%v", conn.prepared, calls, err)
				}
			}
		})
	}
}
