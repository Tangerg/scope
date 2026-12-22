package sqlstore_test

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/core/vectorstore/storetest"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore/sqlstoretest"
)

const fixtureSpace vectorstore.SpaceID = "fixture"

var fixtureNames = sqlstore.Names{Table: "documents", ID: "id", Content: "content", Metadata: "metadata", Embedding: "embedding"}

// table binds a two-dimensional table without a catalog.
type table struct {
	binding   sqlstore.Binding
	bindError error
	created   []int
}

func (t *table) Create(_ context.Context, dimensions int) error {
	t.created = append(t.created, dimensions)
	return nil
}

func (t *table) Bind(context.Context) (sqlstore.Binding, error) { return t.binding, t.bindError }

func fixtureBinding() sqlstore.Binding {
	return sqlstore.Binding{
		Dialect: sqlstore.Dialect{
			Names: fixtureNames, Source: "documents", Distance: "distance_to(embedding, ?)",
			Upsert: "UPSERT", Limit: "LIMIT %s",
			Ranking:  sqlstore.Isolation{Options: &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, Statements: []string{"HOLD SNAPSHOT"}},
			Deletion: sqlstore.Isolation{Options: &sql.TxOptions{Isolation: sql.LevelSerializable}},
		},
		Dimensions:  2,
		IDBytes:     16,
		CheckVector: func(vector.Coordinates[float32]) error { return nil },
		Score:       vectorstore.ScoreFromDistance,
	}
}

func newStore(t *testing.T, database *sqlstoretest.Database, binding sqlstore.Binding) *sqlstore.Store {
	t.Helper()
	store, err := sqlstore.NewStore(t.Context(), sqlstore.StoreConfig{Provider: "fixture", DB: database.Open(t), Names: fixtureNames, Table: &table{binding: binding}, Space: fixtureSpace})
	if err != nil {
		t.Fatal(err)
	}
	return store
}

func fixtureBatch(ids ...string) *vectorstore.Batch {
	batch := &vectorstore.Batch{Space: fixtureSpace}
	for _, id := range ids {
		batch.Records = append(batch.Records, vectorstore.Record{Document: &document.Document{ID: id, Text: "text of " + id}, Values: []float64{1, 0}})
	}
	return batch
}

func fixtureQuery(predicate filter.Predicate) *vectorstore.Query {
	return &vectorstore.Query{Space: fixtureSpace, Values: []float64{1, 0}, Options: vectorstore.SearchOptions{Filter: predicate, TopK: 2}}
}

func fixtureBudget() vectorstore.ScanBudget {
	return vectorstore.ScanBudget{MaxRecords: 10000, MaxBytes: 1 << 20, Timeout: time.Minute}
}

func TestStoreConformance(t *testing.T) {
	storetest.Run(t, new(sqlstore.Store), storetest.Capabilities{Upserter: true, Querier: true, IDDeleter: true})
}

func TestConstructionCreatesOnRequestAndAdmitsTheDeclaredTable(t *testing.T) {
	failure := errors.New("native failure")
	for _, test := range []struct {
		name      string
		create    vectorstore.CreateDimensions
		bindError error
		created   []int
		want      error
	}{
		{name: "existing"},
		{name: "created", create: 2, created: []int{2}},
		{name: "another width", create: 3, created: []int{3}, want: vectorstore.ErrIncompatibleSpace},
		{name: "rejected table", bindError: failure, want: failure},
	} {
		t.Run(test.name, func(t *testing.T) {
			native := &table{binding: fixtureBinding(), bindError: test.bindError}
			config := sqlstore.StoreConfig{Provider: "fixture", DB: new(sqlstoretest.Database).Open(t), Names: fixtureNames, Table: native, Space: fixtureSpace, CreateDimensions: test.create}
			store, err := sqlstore.NewStore(t.Context(), config)
			if !errors.Is(err, test.want) || (store == nil) != (test.want != nil) || !slices.Equal(native.created, test.created) {
				t.Fatalf("store=%v error=%v created=%v", store, err, native.created)
			}
		})
	}
}

func TestConfigurationNamesItsInvalidField(t *testing.T) {
	valid := sqlstore.StoreConfig{Provider: "fixture", DB: new(sqlstoretest.Database).Open(t), Names: fixtureNames, Table: &table{}, Space: fixtureSpace}
	if err := valid.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		want   string
		change func(*sqlstore.StoreConfig)
	}{
		{"DB is required", func(c *sqlstore.StoreConfig) { c.DB = nil }},
		{"Table is required", func(c *sqlstore.StoreConfig) { c.Table = (*table)(nil) }},
		{"space ID", func(c *sqlstore.StoreConfig) { c.Space = "" }},
		{"CreateDimensions", func(c *sqlstore.StoreConfig) { c.CreateDimensions = -1 }},
		{"SchemaName", func(c *sqlstore.StoreConfig) { c.Names.Schema = "bad.schema" }},
		{"TableName", func(c *sqlstore.StoreConfig) { c.Names.Table = "bad`table" }},
		{"IDColumn", func(c *sqlstore.StoreConfig) { c.Names.ID = "" }},
		{"ContentColumn", func(c *sqlstore.StoreConfig) { c.Names.Content = "1content" }},
		{"MetadataColumn", func(c *sqlstore.StoreConfig) { c.Names.Metadata = "bad metadata" }},
		{"EmbeddingColumn", func(c *sqlstore.StoreConfig) { c.Names.Embedding = `"embedding"` }},
		{"IDColumn and EmbeddingColumn must name distinct columns", func(c *sqlstore.StoreConfig) { c.Names.Embedding = "ID" }},
	} {
		t.Run(test.want, func(t *testing.T) {
			config := valid
			test.change(&config)
			if err := config.Validate(); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("Validate = %v", err)
			}
			if store, err := sqlstore.NewStore(t.Context(), config); store != nil || err == nil {
				t.Fatalf("NewStore = %v, %v", store, err)
			}
		})
	}
}

func TestUpsertAdmitsTheWholeBatchBeforeItsFirstRow(t *testing.T) {
	var facts metadata.Map
	if err := facts.Set("value", "xx"); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		change func(*vectorstore.Batch)
		want   error
	}{
		{"another space", func(b *vectorstore.Batch) { b.Space = "other" }, vectorstore.ErrIncompatibleSpace},
		{"ID capacity", func(b *vectorstore.Batch) { b.Records[1].Document.ID = strings.Repeat("é", 9) }, vectorstore.ErrInvalidDocument},
		{"content capacity", func(b *vectorstore.Batch) { b.Records[1].Document.Text = strings.Repeat("界", 6) }, vectorstore.ErrInvalidDocument},
		{"encoded metadata capacity", func(b *vectorstore.Batch) { b.Records[1].Document.Metadata = facts }, vectorstore.ErrInvalidDocument},
		{"width", func(b *vectorstore.Batch) { b.Records[0].Values, b.Records[1].Values = []float64{1}, []float64{1} }, vectorstore.ErrIncompatibleSpace},
		{"float32 overflow", func(b *vectorstore.Batch) { b.Records[1].Values = []float64{math.MaxFloat64, 0} }, vectorstore.ErrInvalidRequest},
		{"metric domain", func(b *vectorstore.Batch) { b.Records[1].Values = []float64{0, 0} }, vectorstore.ErrInvalidRequest},
	} {
		t.Run(test.name, func(t *testing.T) {
			database := new(sqlstoretest.Database)
			binding := fixtureBinding()
			binding.ContentBytes, binding.MetadataBytes = 17, 13
			binding.CheckVector = vector.Coordinates[float32].ValidateDirection
			batch := fixtureBatch("one", "two")
			test.change(batch)
			if err := newStore(t, database, binding).Upsert(t.Context(), batch); !errors.Is(err, test.want) || len(database.Sent) != 0 {
				t.Fatalf("error=%v sent=%v", err, database.Sent)
			}
		})
	}
}

func TestNativeCapacitiesAreInclusive(t *testing.T) {
	var facts metadata.Map
	if err := facts.Set("value", "x"); err != nil {
		t.Fatal(err)
	}
	binding := fixtureBinding()
	binding.ContentBytes, binding.MetadataBytes = 15, int64(len(`{"value":"x"}`))
	store := newStore(t, new(sqlstoretest.Database), binding)
	if err := store.CheckDocument(&document.Document{ID: strings.Repeat("é", 8), Text: strings.Repeat("界", 5), Metadata: facts}); err != nil {
		t.Fatal(err)
	}
}

func TestUpsertReportsEachRowOnce(t *testing.T) {
	failure := errors.New("response lost")
	for _, test := range []struct {
		name  string
		stop  func(id string, cancel context.CancelFunc) error
		cause error
		sent  int
		want  vectorstore.WriteOutcome
	}{
		{name: "complete", stop: func(string, context.CancelFunc) error { return nil }, sent: 3},
		{
			name: "failed row", cause: failure, sent: 2,
			stop: func(id string, _ context.CancelFunc) error {
				if id == "two" {
					return failure
				}
				return nil
			},
			want: vectorstore.WriteOutcome{Acknowledged: []string{"one"}, Unconfirmed: []string{"two"}, Unattempted: []string{"three"}},
		},
		{
			name: "canceled between rows", cause: context.Canceled, sent: 1,
			stop: func(_ string, cancel context.CancelFunc) error { cancel(); return nil },
			want: vectorstore.WriteOutcome{Acknowledged: []string{"one"}, Unattempted: []string{"two", "three"}},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			database := &sqlstoretest.Database{Exec: func(s sqlstoretest.Statement) (int64, error) {
				id := string(s.Args[0].([]byte))
				if s.SQL != "UPSERT" || !reflect.DeepEqual(s.Args[1:], []any{"text of " + id, []byte("null"), "[1,0]"}) {
					t.Errorf("row = %v", s)
				}
				return 1, test.stop(id, cancel)
			}}
			err := newStore(t, database, fixtureBinding()).Upsert(ctx, fixtureBatch("one", "two", "three"))
			write, partial := errors.AsType[*vectorstore.WriteError](err)
			if !errors.Is(err, test.cause) || partial != (test.cause != nil) || len(database.Sent) != test.sent || database.OpenReads != 0 {
				t.Fatalf("error=%v sent=%v open=%d", err, database.Sent, database.OpenReads)
			}
			if partial && !reflect.DeepEqual(write.Outcome(), test.want) {
				t.Fatalf("outcome = %+v", write.Outcome())
			}
		})
	}
}

func TestUpsertEncodesNativeRowValues(t *testing.T) {
	database := new(sqlstoretest.Database)
	binding := fixtureBinding()
	type lob struct{ value string }
	binding.EncodeRow = func(_ context.Context, content string, metadata []byte) (any, any, error) {
		return lob{content}, lob{string(metadata)}, nil
	}
	if err := newStore(t, database, binding).Upsert(t.Context(), fixtureBatch("one")); err != nil {
		t.Fatal(err)
	}
	if want := []any{[]byte("one"), lob{"text of one"}, lob{"null"}, "[1,0]"}; !reflect.DeepEqual(database.Sent[0].Args, want) {
		t.Fatalf("row = %v", database.Sent[0].Args)
	}
}

func TestQueriesRefuseWhatTheyCannotAnswer(t *testing.T) {
	database := new(sqlstoretest.Database)
	store := newStore(t, database, fixtureBinding())
	predicate := filter.EQ("keep", true)
	if response, err := store.Query(t.Context(), fixtureQuery(predicate)); response != nil || !errors.Is(err, vectorstore.ErrUnsupportedFilter) {
		t.Fatalf("filtered native query = %v, %v", response, err)
	}
	if response, err := store.QueryByScan(t.Context(), fixtureQuery(filter.Predicate{}), fixtureBudget()); response != nil || !errors.Is(err, filter.ErrMissingPredicate) {
		t.Fatalf("scan without a predicate = %v, %v", response, err)
	}
	if response, err := store.QueryByScan(t.Context(), fixtureQuery(predicate), vectorstore.ScanBudget{}); response != nil || !errors.Is(err, vectorstore.ErrInvalidOptions) {
		t.Fatalf("scan without a budget = %v, %v", response, err)
	}
	if err := store.DeleteMatching(t.Context(), filter.EQ("", true), fixtureBudget()); err == nil {
		t.Fatal("deletion accepted an invalid predicate")
	}
	if len(database.Sent) != 0 {
		t.Fatalf("refused operations reached the database: %v", database.Sent)
	}
}

func TestRankedRowsAreValidatedBeforeMinScore(t *testing.T) {
	valid := []driver.Value{[]byte("valid"), "text", []byte("{}"), 0.0}
	for _, test := range []struct {
		name string
		row  []driver.Value
	}{
		{"missing ID", []driver.Value{[]byte{}, "text", []byte("null"), 9.0}},
		{"missing content", []driver.Value{[]byte("bad"), nil, []byte("null"), 9.0}},
		{"invalid UTF-8 content", []driver.Value{[]byte("bad"), "\xff", []byte("null"), 9.0}},
		{"array metadata", []driver.Value{[]byte("bad"), "text", []byte("[]"), 9.0}},
		{"malformed metadata", []driver.Value{[]byte("bad"), "text", []byte("{"), 9.0}},
		{"undefined distance", []driver.Value{[]byte("bad"), "text", []byte("null"), nil}},
		{"nonfinite distance", []driver.Value{[]byte("bad"), "text", []byte("null"), math.NaN()}},
	} {
		t.Run(test.name, func(t *testing.T) {
			database := &sqlstoretest.Database{Query: func(sqlstoretest.Statement) ([][]driver.Value, error) {
				return [][]driver.Value{valid, test.row}, nil
			}}
			query := fixtureQuery(filter.Predicate{})
			query.Options.MinScore = 0.5
			response, err := newStore(t, database, fixtureBinding()).Query(t.Context(), query)
			if response != nil || err == nil || database.OpenReads != 0 {
				t.Fatalf("response=%v error=%v open=%d", response, err, database.OpenReads)
			}
		})
	}
}

func TestQueryOmitsRowsBelowMinScore(t *testing.T) {
	database := &sqlstoretest.Database{Query: func(sqlstoretest.Statement) ([][]driver.Value, error) {
		return [][]driver.Value{{[]byte("near"), "text", []byte("null"), 0.0}, {[]byte("far"), "text", []byte("{}"), 9.0}}, nil
	}}
	query := fixtureQuery(filter.Predicate{})
	query.Options.MinScore = 0.5
	response, err := newStore(t, database, fixtureBinding()).Query(t.Context(), query)
	if err != nil || len(response.Results) != 1 || response.Results[0].Document.ID != "near" {
		t.Fatalf("response=%v error=%v", response, err)
	}
	want := sqlstoretest.Statement{SQL: "SELECT id, content, metadata, distance_to(embedding, ?) AS distance FROM documents ORDER BY distance ASC, id ASC LIMIT ?", Args: []any{"[1,0]", 2}}
	if !reflect.DeepEqual(database.Sent, []sqlstoretest.Statement{want}) || len(database.Transactions) != 0 {
		t.Fatalf("sent %v in %v", database.Sent, database.Transactions)
	}
}

// source answers a scan over a full first page and a one-row tail.
type source struct {
	database sqlstoretest.Database
	first    [][]driver.Value
	tail     [][]driver.Value
	ranked   map[string]float64
}

const (
	firstPage = "SELECT id, metadata FROM documents ORDER BY id ASC LIMIT ?"
	nextPage  = "SELECT id, metadata FROM documents WHERE id > ? ORDER BY id ASC LIMIT ?"
)

func newSource() *source {
	s := &source{ranked: make(map[string]float64), tail: [][]driver.Value{{[]byte("tail"), []byte(`{"keep":true}`)}}}
	for index := range 512 {
		s.first = append(s.first, []driver.Value{fmt.Appendf(nil, "id-%04d", index), []byte(`{}`)})
	}
	s.first[0][1] = []byte(`{"keep":true}`)
	s.database.Query = s.answer
	return s
}

func (s *source) answer(statement sqlstoretest.Statement) ([][]driver.Value, error) {
	switch {
	case statement.SQL == firstPage && reflect.DeepEqual(statement.Args, []any{512}):
		return s.first, nil
	case statement.SQL == nextPage && reflect.DeepEqual(statement.Args, []any{[]byte("id-0511"), 512}):
		return s.tail, nil
	case strings.Contains(statement.SQL, " AS distance "):
		var rows [][]driver.Value
		for _, id := range statement.Args[1 : len(statement.Args)-1] {
			rows = append(rows, []driver.Value{id, "text", []byte(`{"keep":true}`), s.ranked[string(id.([]byte))]})
		}
		return rows, nil
	default:
		return nil, fmt.Errorf("unexpected read: %v", statement)
	}
}

// bytes is what one complete read of the source charges.
func (s *source) bytes() (total int64) {
	for _, row := range slices.Concat(s.first, s.tail) {
		total += int64(len(row[0].([]byte)) + len(row[1].([]byte)))
	}
	return total
}

func TestScanRanksEveryPageOnOneSnapshot(t *testing.T) {
	s := newSource()
	s.first[1][1] = []byte(`{"keep":true}`)
	s.ranked = map[string]float64{"id-0000": 2, "id-0001": 1, "tail": 1}
	response, err := newStore(t, &s.database, fixtureBinding()).QueryByScan(t.Context(), fixtureQuery(filter.EQ("keep", true)), fixtureBudget())
	if err != nil || len(response.Results) != 2 || response.Results[0].Document.ID != "id-0001" || response.Results[1].Document.ID != "tail" {
		t.Fatalf("response=%+v error=%v", response, err)
	}
	rank := "SELECT id, content, metadata, distance_to(embedding, ?) AS distance FROM documents WHERE id IN (%s) ORDER BY distance ASC, id ASC LIMIT ?"
	if want := []string{"HOLD SNAPSHOT", firstPage, fmt.Sprintf(rank, "?, ?"), nextPage, fmt.Sprintf(rank, "?")}; !slices.Equal(s.database.Take(), want) {
		t.Fatalf("scan sent another sequence than %q", want)
	}
	if want := []sql.TxOptions{{Isolation: sql.LevelRepeatableRead, ReadOnly: true}}; !slices.Equal(s.database.Transactions, want) || s.database.Commits != 1 || s.database.Rollbacks != 0 {
		t.Fatalf("transactions=%v commits=%d rollbacks=%d", s.database.Transactions, s.database.Commits, s.database.Rollbacks)
	}
}

func TestDeletionValidatesEveryPageBeforeItsFirstWrite(t *testing.T) {
	failure := errors.New("native failure")
	const deletion = "DELETE FROM documents WHERE id IN (?)"
	for _, test := range []struct {
		name    string
		change  func(*source)
		want    error
		deleted []string
		commits int
	}{
		{name: "complete", deleted: []string{"id-0000", "tail"}, commits: 1},
		{name: "no match on the first page", change: func(s *source) { s.first[0][1] = []byte(`{}`) }, deleted: []string{"tail"}, commits: 1},
		{name: "late malformed metadata", change: func(s *source) { s.tail[0][1] = []byte(`{`) }},
		{name: "no match on the last page", change: func(s *source) { s.tail[0][1] = []byte(`{"keep":7}`) }, deleted: []string{"id-0000"}, commits: 1},
		{name: "late read failure", want: failure, change: func(s *source) {
			s.database.Query = func(statement sqlstoretest.Statement) ([][]driver.Value, error) {
				if statement.SQL == nextPage {
					return nil, failure
				}
				return s.answer(statement)
			}
		}},
		{name: "rejected write", want: failure, deleted: []string{"id-0000"}, change: func(s *source) {
			s.database.Exec = func(sqlstoretest.Statement) (int64, error) { return 0, failure }
		}},
		{name: "unconfirmed match", deleted: []string{"id-0000"}, change: func(s *source) {
			s.database.Exec = func(sqlstoretest.Statement) (int64, error) { return 0, nil }
		}},
		{name: "failed commit", want: failure, deleted: []string{"id-0000", "tail"}, commits: 1, change: func(s *source) { s.database.CommitError = failure }},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newSource()
			if test.change != nil {
				test.change(s)
			}
			err := newStore(t, &s.database, fixtureBinding()).DeleteMatching(t.Context(), filter.EQ("keep", true), fixtureBudget())
			succeeds := test.commits == 1 && s.database.CommitError == nil
			if succeeds != (err == nil) || test.want != nil && !errors.Is(err, test.want) {
				t.Fatalf("error = %v", err)
			}
			var deleted []string
			for _, statement := range s.database.Sent {
				if statement.SQL == deletion {
					deleted = append(deleted, string(statement.Args[0].([]byte)))
				}
			}
			if !slices.Equal(deleted, test.deleted) || s.database.Commits != test.commits || s.database.Rollbacks != 1-test.commits || s.database.OpenReads != 0 {
				t.Fatalf("deleted=%v commits=%d rollbacks=%d open=%d", deleted, s.database.Commits, s.database.Rollbacks, s.database.OpenReads)
			}
		})
	}
}

func TestConditionalDeletionRepeatsTheMetadataItSelectedBy(t *testing.T) {
	s := newSource()
	s.first[1][1] = []byte(`{ "keep" : true }`)
	s.database.Exec = func(statement sqlstoretest.Statement) (int64, error) { return int64(len(statement.Args) / 2), nil }
	binding := fixtureBinding()
	binding.Dialect.ConditionalDelete = true
	if err := newStore(t, &s.database, binding).DeleteMatching(t.Context(), filter.EQ("keep", true), fixtureBudget()); err != nil {
		t.Fatal(err)
	}
	want := []sqlstoretest.Statement{
		{SQL: "DELETE FROM documents WHERE (id = ? AND metadata = ?) OR (id = ? AND metadata = ?)", Args: []any{[]byte("id-0000"), []byte(`{"keep":true}`), []byte("id-0001"), []byte(`{ "keep" : true }`)}},
		{SQL: "DELETE FROM documents WHERE (id = ? AND metadata = ?)", Args: []any{[]byte("tail"), []byte(`{"keep":true}`)}},
	}
	if !reflect.DeepEqual(s.database.Sent[2:], want) {
		t.Fatalf("sent %v", s.database.Sent[2:])
	}
}

func TestScanChargesEachRowItReads(t *testing.T) {
	exact := vectorstore.ScanBudget{MaxRecords: 513, MaxBytes: newSource().bytes(), Timeout: time.Minute}
	for _, test := range []struct {
		name   string
		budget vectorstore.ScanBudget
		want   error
	}{
		{"exact", exact, nil},
		{"one record short", vectorstore.ScanBudget{MaxRecords: exact.MaxRecords - 1, MaxBytes: exact.MaxBytes, Timeout: time.Minute}, vectorstore.ErrScanBudget},
		{"one byte short", vectorstore.ScanBudget{MaxRecords: exact.MaxRecords, MaxBytes: exact.MaxBytes - 1, Timeout: time.Minute}, vectorstore.ErrScanBudget},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := newSource()
			store := newStore(t, &s.database, fixtureBinding())
			response, err := store.QueryByScan(t.Context(), fixtureQuery(filter.EQ("keep", true)), test.budget)
			if !errors.Is(err, test.want) || (response == nil) != (test.want != nil) {
				t.Fatalf("query = %v, %v", response, err)
			}
			s.database.Take()
			if err := store.DeleteMatching(t.Context(), filter.EQ("keep", true), test.budget); !errors.Is(err, test.want) {
				t.Fatalf("delete = %v", err)
			}
			wrote := slices.ContainsFunc(s.database.Take(), func(sent string) bool { return strings.HasPrefix(sent, "DELETE") })
			if wrote != (test.want == nil) || s.database.OpenReads != 0 {
				t.Fatalf("wrote=%v open=%d", wrote, s.database.OpenReads)
			}
		})
	}
}

func TestScanReleasesItsTransactionOnPanicAndKeepsRollbackErrors(t *testing.T) {
	failure, cleanup := errors.New("native failure"), errors.New("rollback failed")
	s := newSource()
	s.database.RollbackError = cleanup
	s.database.Exec = func(sqlstoretest.Statement) (int64, error) { return 0, failure }
	store := newStore(t, &s.database, fixtureBinding())
	if err := store.DeleteMatching(t.Context(), filter.EQ("keep", true), fixtureBudget()); !errors.Is(err, failure) || !errors.Is(err, cleanup) {
		t.Fatalf("error = %v", err)
	}
	s = newSource()
	binding := fixtureBinding()
	binding.Score = func(float64) vectorstore.Score { panic("score") }
	store = newStore(t, &s.database, binding)
	func() {
		defer func() {
			if recovered := recover(); recovered != "score" {
				t.Fatalf("recovered %v", recovered)
			}
		}()
		_, _ = store.QueryByScan(t.Context(), fixtureQuery(filter.EQ("keep", true)), fixtureBudget())
	}()
	if s.database.Commits != 0 || s.database.Rollbacks != 1 {
		t.Fatalf("commits=%d rollbacks=%d", s.database.Commits, s.database.Rollbacks)
	}
}

func TestDeleteIDsSendsDistinctBinaryIDs(t *testing.T) {
	database := new(sqlstoretest.Database)
	store := newStore(t, database, fixtureBinding())
	if err := store.DeleteIDs(t.Context(), nil); err != nil || len(database.Sent) != 0 {
		t.Fatalf("empty deletion = %v, %v", err, database.Sent)
	}
	if err := store.DeleteIDs(t.Context(), []string{"a", "A", "a"}); err != nil {
		t.Fatal(err)
	}
	if want := (sqlstoretest.Statement{SQL: "DELETE FROM documents WHERE id IN (?, ?)", Args: []any{[]byte("a"), []byte("A")}}); !reflect.DeepEqual(database.Sent, []sqlstoretest.Statement{want}) {
		t.Fatalf("sent %v", database.Sent)
	}
}

func TestNumberedParametersCountTheVectorAndResumePoint(t *testing.T) {
	s := newSource()
	binding := fixtureBinding()
	binding.Dialect.ParameterPrefix = ":"
	binding.Dialect.Distance = "distance_to(embedding, :1)"
	binding.Dialect.Limit = "FETCH FIRST %s ROWS ONLY"
	binding.Dialect.Ranking = sqlstore.Isolation{}
	s.database.Query = func(statement sqlstoretest.Statement) ([][]driver.Value, error) {
		if strings.Contains(statement.SQL, " AS distance ") {
			return nil, nil
		}
		if len(statement.Args) == 1 {
			return s.first, nil
		}
		return s.tail, nil
	}
	store := newStore(t, &s.database, binding)
	if _, err := store.QueryByScan(t.Context(), fixtureQuery(filter.EQ("keep", true)), fixtureBudget()); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteIDs(t.Context(), []string{"a", "b"}); err != nil {
		t.Fatal(err)
	}
	const rank = "SELECT id, content, metadata, distance_to(embedding, :1) AS distance FROM documents WHERE id IN (:2) ORDER BY distance ASC, id ASC FETCH FIRST :3 ROWS ONLY"
	want := []string{
		"SELECT id, metadata FROM documents ORDER BY id ASC FETCH FIRST :1 ROWS ONLY", rank,
		"SELECT id, metadata FROM documents WHERE id > :1 ORDER BY id ASC FETCH FIRST :2 ROWS ONLY", rank,
		"DELETE FROM documents WHERE id IN (:1, :2)",
	}
	if got := s.database.Take(); !slices.Equal(got, want) {
		t.Fatalf("sent %q", got)
	}
}
