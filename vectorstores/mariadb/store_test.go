package mariadb

import (
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/Tangerg/scope/core/document"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

const fixtureSpace vectorstore.SpaceID = "native-test-space"

func fixtureVector(_ string) []float64 { return []float64{1, 0} }

func fixtureBatch(docs []*document.Document) *vectorstore.Batch {
	b := &vectorstore.Batch{Space: fixtureSpace}
	for _, doc := range docs {
		b.Records = append(b.Records, vectorstore.Record{Document: doc, Values: fixtureVector(doc.Text)})
	}
	return b
}

func fixtureBudget() vectorstore.ScanBudget {
	return vectorstore.ScanBudget{MaxRecords: 10000, MaxBytes: 32 << 20, Timeout: time.Minute}
}

func closedDatabase(t *testing.T) (*sql.DB, error) {
	t.Helper()
	config := mysql.NewConfig()
	config.Net = "unix"
	config.Addr = t.TempDir() + "/absent.sock"
	connector, err := mysql.NewConnector(config)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	closedErr := db.PingContext(t.Context())
	if closedErr == nil {
		t.Fatal("closed database accepted a connection")
	}
	return db, closedErr
}

// offlineStore binds the two-dimensional TEXT and LONGTEXT table its fixtures
// declare, without reading the catalog.
func offlineStore(t *testing.T, db *sql.DB) *Store {
	t.Helper()
	binding := nativeBinding{
		dimensions: 2,
		content:    nativeTextColumn{name: "content", dataType: "text", charset: "utf8mb4", maxBytes: 65535},
		metadata:   nativeTextColumn{name: "facts", dataType: "longtext", charset: "utf8mb4", maxBytes: 4294967295},
	}
	return &Store{db: db, tableName: "documents", idColumn: "id", contentColumn: "content", metadataColumn: "facts", embeddingColumn: "embedding", space: fixtureSpace, distanceMetric: DistanceCosine, binding: binding}
}

// catalogStore binds whatever table the fixture catalog declares.
func catalogStore(t *testing.T, db *sql.DB) *Store {
	t.Helper()
	store := offlineStore(t, db)
	binding, err := store.readBinding(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	store.binding = binding
	return store
}

func TestClosedDatabaseFailuresPreserveEffectsAndCause(t *testing.T) {
	db, closedErr := closedDatabase(t)
	s := offlineStore(t, db)
	q := &vectorstore.Query{Space: fixtureSpace, Values: []float64{1, 0}, Options: vectorstore.SearchOptions{Filter: filter.EQ("tenant", "alpha")}}
	if r, err := s.Query(t.Context(), q); r != nil || !errors.Is(err, vectorstore.ErrUnsupportedFilter) {
		t.Fatalf("filtered native query: %v, %v", r, err)
	}
	if r, err := s.QueryByScan(t.Context(), q, fixtureBudget()); r != nil || !errors.Is(err, closedErr) {
		t.Fatalf("scan: %v, %v", r, err)
	}
	if err := s.DeleteMatching(t.Context(), q.Options.Filter, fixtureBudget()); !errors.Is(err, closedErr) {
		t.Fatalf("delete matching: %v", err)
	}
	if err := s.DeleteIDs(t.Context(), []string{"a", "A", "a "}); !errors.Is(err, closedErr) {
		t.Fatal(err)
	}
	if err := s.Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: "x", Text: "text"}})); !errors.Is(err, closedErr) {
		t.Fatal(err)
	}
}

func TestInvalidLaterRecordOrSpaceDoesNotReachDatabase(t *testing.T) {
	s := offlineStore(t, nil)
	b := fixtureBatch([]*document.Document{{ID: "valid", Text: "text"}, {ID: strings.Repeat("a", documentIDBytes+1), Text: "last"}})
	if err := s.Upsert(t.Context(), b); !errors.Is(err, vectorstore.ErrInvalidDocument) {
		t.Fatal(err)
	}
	q := &vectorstore.Query{Space: "another-space", Values: []float64{1, 0}}
	if res, err := s.Query(t.Context(), q); res != nil || !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Fatalf("%v %v", res, err)
	}
}

func TestConstructionPreservesNativeErrors(t *testing.T) {
	db, closedErr := closedDatabase(t)
	for _, initialize := range []bool{false, true} {
		config := StoreConfig{DB: db, Space: fixtureSpace, CreateDimensions: creationWidth(initialize)}
		store, err := NewStore(t.Context(), config)
		if !errors.Is(err, closedErr) || store != nil {
			t.Fatalf("construct: %v, %v", store, err)
		}
	}
}

// creationWidth is the fixture width when a test provisions its table.
func creationWidth(create bool) vectorstore.CreateDimensions {
	if create {
		return 2
	}
	return 0
}
