//go:build integration

package mariadb

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net"
	"os"
	"slices"
	"strings"

	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/Tangerg/scope/core/document"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore/sqlstoretest"
)

type nativeFixture struct {
	sqlstoretest.Fixture
	schema string
}

// creationWidth is the fixture width when a test provisions its table.
func creationWidth(create bool) vectorstore.CreateDimensions {
	if create {
		return 2
	}
	return 0
}

func newNativeFixture(t *testing.T) *nativeFixture {
	t.Helper()
	dsn := os.Getenv("SCOPE_MARIADB_DSN")
	if dsn == "" {
		t.Fatal("SCOPE_MARIADB_DSN is required with -tags=integration")
	}
	db, err := sql.Open("mysql", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	schema := "scope_filter_" + strings.ToLower(rand.Text())
	f := &nativeFixture{Fixture: sqlstoretest.Fixture{DB: db, Table: schema + ".documents", Space: fixtureSpace, Budget: fixtureBudget(), Vector: fixtureVector}, schema: schema}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		if _, dropErr := db.ExecContext(ctx, "DROP DATABASE IF EXISTS "+schema); dropErr != nil {
			t.Errorf("cleanup isolated database: %v", dropErr)
		}
	})
	f.Store, err = NewStore(t.Context(), f.config(true))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (n *nativeFixture) config(initialize bool) StoreConfig {
	return StoreConfig{DB: n.DB, SchemaName: n.schema, TableName: "documents", MetadataColumn: "facts", Space: fixtureSpace, CreateDimensions: creationWidth(initialize)}
}

func TestLiveMetadataFilters(t *testing.T) {
	newNativeFixture(t).CheckFilters(t)
}

func TestLiveSchemaRejectsNullableMetadata(t *testing.T) {
	f := newNativeFixture(t)
	if _, err := f.DB.ExecContext(t.Context(), "ALTER TABLE "+f.Table+" MODIFY facts JSON NULL"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(t.Context(), f.config(false)); err == nil || !strings.Contains(err.Error(), "metadata column must be NOT NULL") {
		t.Fatalf("a second representation of absent metadata was admitted: %v", err)
	}
}

// interrupted opens a store that runs before once, ahead of its first statement
// carrying the given text.
func (n *nativeFixture) interrupted(t *testing.T, params map[string]string, statement string, before func() error) (*sqlstore.Store, *sql.DB) {
	t.Helper()
	driverConfig, err := mysql.ParseDSN(os.Getenv("SCOPE_MARIADB_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	if driverConfig.Params == nil {
		driverConfig.Params = make(map[string]string)
	}
	maps.Copy(driverConfig.Params, params)
	driverConfig.DialFunc = func(ctx context.Context, network, address string) (net.Conn, error) {
		connection, err := new(net.Dialer).DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		return &sqlstoretest.Interruption{Conn: connection, Statement: statement, Before: before}, nil
	}
	connector, err := mysql.NewConnector(driverConfig)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	config := n.config(false)
	config.DB = db
	store, err := NewStore(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	return store, db
}

func TestLiveScanRanksTheSnapshotItFiltered(t *testing.T) {
	f := newNativeFixture(t)
	docs := sqlstoretest.Documents(t, []any{7})
	if err := f.Install(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	store, _ := f.interrupted(t, nil, sqlstoretest.RankingStatement, func() error {
		_, err := f.DB.ExecContext(t.Context(), "UPDATE "+f.Table+" SET facts = ? WHERE id = ?", []byte(`{"value":"7"}`), []byte(docs[0].ID))
		return err
	})
	f.CheckSnapshot(t, store, docs[0])
}

func TestLiveDocumentIdentity(t *testing.T) {
	newNativeFixture(t).CheckDocumentIdentity(t)
}

func TestLiveSearchAfterReplacement(t *testing.T) {
	f := newNativeFixture(t)
	docs := sqlstoretest.Documents(t, []any{"a", "b", "c"})
	want := []string{docs[0].ID, docs[1].ID, docs[2].ID}
	for iteration := range 100 {
		if err := f.Install(t.Context(), docs); err != nil {
			t.Fatal(err)
		}
		ids, err := f.Search(t.Context(), filter.Predicate{}, len(docs))
		slices.Sort(ids)
		if err != nil || !slices.Equal(ids, want) {
			stored, readErr := f.IDs(t.Context())
			t.Fatalf("replacement %d: search %v, error %v; primary rows %v, read error %v; want %v", iteration, ids, err, stored, readErr, want)
		}
	}
}

func TestLiveSchemaRejectsCompetingIdentity(t *testing.T) {
	for _, test := range []struct{ name, ddl, want string }{
		{"text_ID", "MODIFY id VARCHAR(64) CHARACTER SET latin1 NOT NULL", "VARBINARY(3072)"},
		{"short_ID", "MODIFY id VARBINARY(253) NOT NULL", "VARBINARY(3072)"},
		{"other_unique_fact", "ADD UNIQUE KEY other_identity (content(64))", "entire document ID"},
		{"composite_primary_key", "MODIFY id VARBINARY(64) NOT NULL, DROP PRIMARY KEY, ADD PRIMARY KEY(id, content(1))", "VARBINARY(3072)"},
		{"ID_prefix", "DROP PRIMARY KEY, ADD PRIMARY KEY(id(32))", "entire document ID"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newNativeFixture(t)
			if _, err := f.DB.ExecContext(t.Context(), "ALTER TABLE "+f.Table+" "+test.ddl); err != nil {
				t.Fatal(err)
			}
			for _, initialize := range []bool{false, true} {
				if _, err := NewStore(t.Context(), f.config(initialize)); err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("initialize %v: accepted obsolete identity: %v", initialize, err)
				}
			}
		})
	}
}

func TestLiveIDLimitAndMetadataRoundTrip(t *testing.T) {
	newNativeFixture(t).CheckIDLimit(t, 3072)
}

func TestLiveDefaultDatabaseAndIdentifierCase(t *testing.T) {
	f := newNativeFixture(t)
	driverConfig, err := mysql.ParseDSN(os.Getenv("SCOPE_MARIADB_DSN"))
	if err != nil {
		t.Fatal(err)
	}
	driverConfig.DBName = f.schema
	connector, err := mysql.NewConnector(driverConfig)
	if err != nil {
		t.Fatal(err)
	}
	db := sql.OpenDB(connector)
	t.Cleanup(func() {
		if closeErr := db.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	config := f.config(false)
	config.DB, config.SchemaName, config.IDColumn = db, "", "ID"
	store, err := NewStore(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	docs := sqlstoretest.Documents(t, []any{7})
	if writeErr := store.Upsert(t.Context(), fixtureBatch(docs)); writeErr != nil {
		t.Fatal(writeErr)
	}
	query := &vectorstore.Query{Space: fixtureSpace, Values: f.Vector("query"), Options: vectorstore.SearchOptions{Filter: sqlstoretest.Predicate(t, `value > 3`)}}
	response, err := store.QueryByScan(t.Context(), query, fixtureBudget())
	if err != nil || response == nil || len(response.Results) != 1 || response.Results[0].Document.ID != docs[0].ID {
		t.Fatalf("default database query = %#v, %v", response, err)
	}
}

func TestLiveSchemaRequiresTransactionalStorage(t *testing.T) {
	f := newNativeFixture(t)
	if _, err := f.DB.ExecContext(t.Context(), "ALTER TABLE "+f.Table+" DROP PRIMARY KEY, ENGINE=MyISAM"); err != nil {
		t.Fatal(err)
	}
	if _, err := NewStore(t.Context(), f.config(false)); err == nil || !strings.Contains(err.Error(), "InnoDB") {
		t.Fatalf("non-transactional table accepted: %v", err)
	}
}

func TestLivePagedFilteringAndGlobalRanking(t *testing.T) {
	f := newNativeFixture(t)
	config := f.config(false)
	config.DistanceMetric = DistanceEuclidean
	store, err := NewStore(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	f.Store = store
	f.CheckPagedRanking(t)
}

func TestLivePagedValidationAndDeletionAreAtomic(t *testing.T) {
	f := newNativeFixture(t)
	docs := make([]*document.Document, 1030)
	for index := range docs {
		facts, err := metadata.FromValues(map[string]any{"value": 7})
		if err != nil {
			t.Fatal(err)
		}
		docs[index] = &document.Document{ID: fmt.Sprintf("doc-%04d", index), Text: "filter conformance", Metadata: facts}
	}
	if err := docs[len(docs)-1].Metadata.Set("value", "7"); err != nil {
		t.Fatal(err)
	}
	if err := f.Install(t.Context(), docs); err != nil {
		t.Fatal(err)
	}

	predicate := sqlstoretest.Predicate(t, `value > 3`)
	if _, err := f.Search(t.Context(), predicate, 1); err == nil {
		t.Fatalf("last-page invalid metadata was hidden: %v", err)
	}
	if err := f.Store.DeleteMatching(t.Context(), predicate, fixtureBudget()); err == nil {
		t.Fatal("last-page invalid metadata allowed deletion")
	}
	var want []string
	for _, doc := range docs {
		want = append(want, doc.ID)
	}
	ids, err := f.IDs(t.Context())
	if err != nil || !slices.Equal(ids, want) {
		t.Fatalf("invalid filter changed IDs: %v, %v", ids, err)
	}
	if setErr := docs[len(docs)-1].Metadata.Set("value", 7); setErr != nil {
		t.Fatal(setErr)
	}
	if installErr := f.Install(t.Context(), docs); installErr != nil {
		t.Fatal(installErr)
	}
	trigger := "CREATE TRIGGER " + f.schema + ".reject_last_delete BEFORE DELETE ON " + f.Table + " FOR EACH ROW BEGIN IF OLD.id = 'doc-1029' THEN SIGNAL SQLSTATE '45000' SET MESSAGE_TEXT = 'last page rejected'; END IF; END"
	if _, execErr := f.DB.ExecContext(t.Context(), trigger); execErr != nil {
		t.Fatal(execErr)
	}
	err = f.Store.DeleteMatching(t.Context(), predicate, fixtureBudget())
	var nativeErr *mysql.MySQLError
	if !errors.As(err, &nativeErr) || nativeErr.Number != 1644 {
		t.Fatalf("last-page failure = %v, want native rejection", err)
	}
	ids, err = f.IDs(t.Context())
	if err != nil || !slices.Equal(ids, want) {
		t.Fatalf("failed last page committed earlier deletions: %v, %v", ids, err)
	}
	if f.DB.Stats().InUse != 0 {
		t.Fatal("failed deletion retained a transaction")
	}
}

func TestLiveSpaceAndSourceBudget(t *testing.T) {
	f := newNativeFixture(t)
	config := f.config(false)
	config.Space = "another-space-same-width"
	if st, err := NewStore(t.Context(), config); st != nil || !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Fatalf("rebound foreign space: %v, %v", st, err)
	}
	f.CheckSourceBudget(t, "SELECT SUM(OCTET_LENGTH(id)+COALESCE(OCTET_LENGTH(facts),0)) FROM "+f.Table)
}
