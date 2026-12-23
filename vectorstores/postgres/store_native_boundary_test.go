package postgres

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

type fixtureRows struct {
	pgx.Rows
	rows     [][]any
	position int
	readErr  error
	scanErr  error
}

func (f *fixtureRows) Next() bool {
	if f.position >= len(f.rows) {
		return false
	}
	f.position++
	return true
}

func (f *fixtureRows) Scan(destinations ...any) error {
	if f.scanErr != nil {
		return f.scanErr
	}
	row := f.rows[f.position-1]
	if len(row) != len(destinations) {
		return errors.New("native fixture column count")
	}
	for index, value := range row {
		reflect.ValueOf(destinations[index]).Elem().Set(reflect.ValueOf(value))
	}
	return nil
}

func (f *fixtureRows) Err() error { return f.readErr }
func (f *fixtureRows) Close()     {}

type fixtureQuery struct {
	query func(string) (pgx.Rows, error)
}

func (f fixtureQuery) Query(_ context.Context, statement string, _ ...any) (pgx.Rows, error) {
	return f.query(statement)
}

type fixtureTransaction struct {
	pgx.Tx
	query       func(string) (pgx.Rows, error)
	commits     int
	rollbacks   int
	commitErr   error
	rollbackErr error
}

func (f *fixtureTransaction) Query(_ context.Context, statement string, _ ...any) (pgx.Rows, error) {
	return f.query(statement)
}

func (f *fixtureTransaction) Commit(context.Context) error   { f.commits++; return f.commitErr }
func (f *fixtureTransaction) Rollback(context.Context) error { f.rollbacks++; return f.rollbackErr }

func currentColumns() [][]any {
	return [][]any{{"id", "bytea", -1, true, false, 1}, {"content", "text", -1, true, false, 2}, {"facts", "bytea", -1, true, false, 3}, {"embedding", "vector", 2, true, false, 4}}
}

func TestNativeSchemaOwnsRequiredShape(t *testing.T) {
	for name, alter := range map[string]func(*fixtureRows, *fixtureRows){
		"current":           func(*fixtureRows, *fixtureRows) {},
		"old text identity": func(columns *fixtureRows, _ *fixtureRows) { columns.rows[0][1] = "text" },
		"old JSONB":         func(columns *fixtureRows, _ *fixtureRows) { columns.rows[2][1] = "jsonb" },
		"nullable":          func(columns *fixtureRows, _ *fixtureRows) { columns.rows[2][3] = false },
		"default":           func(columns *fixtureRows, _ *fixtureRows) { columns.rows[2][4] = true },
		"variable width":    func(columns *fixtureRows, _ *fixtureRows) { columns.rows[3][2] = -1 },
		"wrong content":     func(columns *fixtureRows, _ *fixtureRows) { columns.rows[1][1] = "bytea" },
		"extra column": func(columns *fixtureRows, _ *fixtureRows) {
			columns.rows = append(columns.rows, []any{"projection", "text", -1, true, false, 5})
		},
		"missing column":    func(columns *fixtureRows, _ *fixtureRows) { columns.rows = columns.rows[:3] },
		"no primary":        func(_ *fixtureRows, primary *fixtureRows) { primary.rows = nil },
		"composite primary": func(_ *fixtureRows, primary *fixtureRows) { primary.rows[0][0] = []int16{1, 2} },
		"wrong primary":     func(_ *fixtureRows, primary *fixtureRows) { primary.rows[0][0] = []int16{2} },
		"scan failure":      func(columns *fixtureRows, _ *fixtureRows) { columns.scanErr = errors.New("native scan") },
		"source failure":    func(columns *fixtureRows, _ *fixtureRows) { columns.readErr = errors.New("native read") },
		"primary failure":   func(_ *fixtureRows, primary *fixtureRows) { primary.readErr = errors.New("native primary read") },
	} {
		t.Run(name, func(t *testing.T) {
			columns := &fixtureRows{rows: currentColumns()}
			primary := &fixtureRows{rows: [][]any{{[]int16{1}}}}
			alter(columns, primary)
			query := fixtureQuery{query: func(statement string) (pgx.Rows, error) {
				if strings.Contains(statement, "SELECT conname FROM pg_constraint") {
					return &fixtureRows{rows: [][]any{{vectorstore.SpaceID("test").StorageKey()}}}, nil
				}
				if strings.Contains(statement, "pg_constraint") {
					return primary, nil
				}
				return columns, nil
			}}
			store := Store{space: "test", metadataName: "facts", fullTable: `"scope"."documents"`}
			width, err := store.readSchema(t.Context(), query)
			if name == "current" {
				if err != nil || width != 2 {
					t.Fatalf("native schema: width=%d error=%v", width, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("invalid native schema %s accepted", name)
			}
		})
	}
	failure := errors.New("native unavailable")
	query := fixtureQuery{query: func(string) (pgx.Rows, error) { return nil, failure }}
	if _, err := (&Store{}).readSchema(t.Context(), query); !errors.Is(err, failure) {
		t.Fatalf("native query error lost: %v", err)
	}
}

func TestTableHoldsOneSpace(t *testing.T) {
	own, other := vectorstore.SpaceID("test").StorageKey(), vectorstore.SpaceID("other").StorageKey()
	for name, test := range map[string]struct {
		markers [][]any
		want    error
	}{
		"its own marker": {markers: [][]any{{own}}},
		"no marker":      {want: vectorstore.ErrIncompatibleSpace},
		"another marker": {markers: [][]any{{other}}, want: vectorstore.ErrIncompatibleSpace},
		"two markers":    {markers: [][]any{{own}, {other}}, want: vectorstore.ErrIncompatibleSpace},
	} {
		t.Run(name, func(t *testing.T) {
			query := fixtureQuery{query: func(string) (pgx.Rows, error) { return &fixtureRows{rows: test.markers}, nil }}
			if err := (&Store{space: "test"}).requireSpaceBinding(t.Context(), query); !errors.Is(err, test.want) {
				t.Fatalf("error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestRequestWidthRejectedBeforeOpeningTransaction(t *testing.T) {
	config, err := pgxpool.ParseConfig("postgres://fixture@127.0.0.1:1/fixture")
	if err != nil {
		t.Fatal(err)
	}
	config.BeforeConnect = func(context.Context, *pgx.ConnConfig) error {
		return errors.New("invalid input attempted to open a database connection")
	}
	pool, err := pgxpool.NewWithConfig(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := Store{pool: pool, space: "fixture", width: 2, distanceMetric: DistanceCosine}
	if got, err := store.Query(t.Context(), &vectorstore.Query{Space: store.space, Values: []float64{1}}); got != nil || !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Errorf("query result = %v, %v", got, err)
	}
	batch := &vectorstore.Batch{Space: store.space, Records: []vectorstore.Record{{
		Document: &document.Document{ID: "one", Text: "text"},
		Values:   []float64{1},
	}}}
	if err := store.Upsert(t.Context(), batch); !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Fatalf("upsert error = %v", err)
	}
}

func TestNativeSourceValidatedBeforeSelection(t *testing.T) {
	for name, alter := range map[string]func(*fixtureRows){
		"current":      func(*fixtureRows) {},
		"empty ID":     func(rows *fixtureRows) { rows.rows[0][0] = []byte{} },
		"empty text":   func(rows *fixtureRows) { rows.rows[0][1] = "" },
		"bad metadata": func(rows *fixtureRows) { rows.rows[0][2] = []byte("[]") },
		"scan failure": func(rows *fixtureRows) { rows.scanErr = errors.New("native scan") },
		"read failure": func(rows *fixtureRows) { rows.readErr = errors.New("native read") },
	} {
		t.Run(name, func(t *testing.T) {
			rows := &fixtureRows{rows: [][]any{{[]byte("one"), "text", []byte("null")}}}
			alter(rows)
			transaction := &fixtureTransaction{query: func(statement string) (pgx.Rows, error) {
				if strings.Contains(statement, "FOR UPDATE") {
					t.Error("read-only scan attempted row locking")
				}
				return rows, nil
			}}
			store := Store{distanceMetric: DistanceCosine, metadataColumn: "facts", fullTable: "documents", width: 2}
			docs, err := store.selectRecords(t.Context(), transaction, filter.Predicate{})
			if name == "current" {
				if err != nil || len(docs) != 1 || !docs[0].Metadata.IsZero() {
					t.Fatalf("native source: docs=%v error=%v", docs, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("invalid source %s accepted", name)
			}
		})
	}
}

func TestTransactionRollbackNeverCommitsAndPreservesFailures(t *testing.T) {
	failure := errors.New("native failure")
	for name, operationErr := range map[string]error{"success": nil, "failure": failure} {
		t.Run(name, func(t *testing.T) {
			transaction := &fixtureTransaction{rollbackErr: pgx.ErrTxClosed}
			store := Store{}
			err := operationErr
			store.rollbackTransaction(t.Context(), transaction, &err)

			if transaction.commits != 0 || transaction.rollbacks != 1 || !errors.Is(err, operationErr) {
				t.Fatalf("transaction: commits=%d rollbacks=%d error=%v", transaction.commits, transaction.rollbacks, err)
			}
		})
	}
	transaction := &fixtureTransaction{commitErr: failure, rollbackErr: errors.New("rollback failure")}
	err := failure
	(&Store{}).rollbackTransaction(t.Context(), transaction, &err)
	if !errors.Is(err, failure) || !errors.Is(err, transaction.rollbackErr) {
		t.Fatalf("finalization cause lost: %v", err)
	}
}
