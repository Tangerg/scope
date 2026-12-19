//go:build integration

package tidb

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"slices"
	"strings"
	"sync"

	"testing"
	"time"

	"github.com/go-sql-driver/mysql"

	"github.com/Tangerg/scope/core/document"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore/sqlstoretest"
)

type nativeFixture struct {
	sqlstoretest.Fixture[*Store]
	schema string
}

func newNativeFixture(t *testing.T) *nativeFixture {
	t.Helper()
	dsn := os.Getenv("SCOPE_TIDB_DSN")
	if dsn == "" {
		t.Fatal("SCOPE_TIDB_DSN is required with -tags=integration")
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
	f := &nativeFixture{Fixture: sqlstoretest.Fixture[*Store]{DB: db, Table: schema + ".documents", Space: fixtureSpace, Budget: fixtureBudget(), Vector: fixtureVector}, schema: schema}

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
	f := newNativeFixture(t)
	f.CheckFilters(t)
	t.Run("snapshot", func(t *testing.T) { nativeFilterSnapshot(t, f) })
}

func nativeFilterSnapshot(t *testing.T, f *nativeFixture) {
	t.Helper()
	docs := sqlstoretest.Documents(t, []any{7})
	if err := f.Install(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	budget := fixtureBudget()
	predicate := sqlstoretest.Predicate(t, `value > 3`)
	tx, err := f.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := f.Store.checkFilterBudget(ctx, tx, budget); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DB.ExecContext(ctx, "UPDATE "+f.Table+" SET facts = ? WHERE id = ?", `{"value":"7"}`, docs[0].ID); err != nil {
		t.Fatal(err)
	}
	var count int
	for matches, err := range f.Store.filterPages(ctx, tx, predicate) {
		if err != nil {
			t.Fatal(err)
		}
		count += len(matches)
	}
	if count != 1 {
		t.Fatalf("existing scan returned %d matches after the native update, want 1", count)
	}
}

func TestLiveDocumentIdentity(t *testing.T) {
	newNativeFixture(t).CheckDocumentIdentity(t)
}

func TestLiveConstructionDoesNotRequireANNInfrastructure(t *testing.T) {
	f := newNativeFixture(t)
	for _, metric := range []DistanceMetric{DistanceCosine, DistanceL2, DistanceNegativeIP} {
		config := f.config(true)
		config.DistanceMetric = metric
		store, err := NewStore(t.Context(), config)
		if err != nil {
			t.Fatalf("construction with %s requires unrelated ANN infrastructure: %v", metric, err)
		}
		if writeErr := store.Upsert(t.Context(), fixtureBatch(sqlstoretest.Documents(t, []any{7}))); writeErr != nil {
			t.Fatal(writeErr)
		}
		response, err := store.Query(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: f.Vector("query")})
		if err != nil || response == nil || len(response.Results) != 1 {
			t.Fatalf("native %s search = %#v, %v", metric, response, err)
		}
	}
}

func TestLiveMetadataRetainsEncodedNumbers(t *testing.T) {
	f := newNativeFixture(t)
	for _, number := range []json.Number{"0.100000000000000000001", "1e400", "1e-400"} {
		t.Run(number.String(), func(t *testing.T) {
			docs := sqlstoretest.Documents(t, []any{number})
			if err := f.Install(t.Context(), docs); err != nil {
				t.Fatal(err)
			}
			response, err := f.Read(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: f.Vector("query")})
			if err != nil || response == nil || len(response.Results) != 1 {
				t.Fatalf("metadata round trip = %#v, %v", response, err)
			}
			if !response.Results[0].Document.Metadata.Equal(docs[0].Metadata) {
				t.Fatalf("database changed encoded metadata: %s", response.Results[0].Document.Metadata.Raw("value"))
			}
		})
	}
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
	for _, test := range []struct{ name, columns, want string }{
		{"text_ID", "id VARCHAR(64) CHARACTER SET latin1 NOT NULL PRIMARY KEY, content TEXT, facts LONGBLOB NOT NULL", "VARBINARY(3072)"},
		{"short_ID", "id VARBINARY(253) NOT NULL PRIMARY KEY, content TEXT, facts LONGBLOB NOT NULL", "VARBINARY(3072)"},
		{"other_unique_fact", "id VARBINARY(3072) NOT NULL PRIMARY KEY, content TEXT, facts LONGBLOB NOT NULL, UNIQUE KEY other_identity (content(64))", "entire document ID"},
		{"composite_primary_key", "id VARBINARY(3072) NOT NULL, content VARCHAR(64) NOT NULL, facts LONGBLOB NOT NULL, PRIMARY KEY(id(3068), content(1)) NONCLUSTERED", "entire document ID"},
		{"ID_prefix", "id VARBINARY(3072) NOT NULL, content TEXT, facts LONGBLOB NOT NULL, PRIMARY KEY(id(32)) NONCLUSTERED", "entire document ID"},
		{"missing_primary_key", "id VARBINARY(3072) NOT NULL UNIQUE, content TEXT, facts LONGBLOB NOT NULL", "sole primary key"},
		{"native_JSON_metadata", "id VARBINARY(3072) NOT NULL PRIMARY KEY, content TEXT, facts JSON NOT NULL", "LONGBLOB NOT NULL"},
		{"nullable_metadata", "id VARBINARY(3072) NOT NULL PRIMARY KEY, content TEXT, facts LONGBLOB", "LONGBLOB NOT NULL"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newNativeFixture(t)
			if _, err := f.DB.ExecContext(t.Context(), "DROP TABLE "+f.Table); err != nil {
				t.Fatal(err)
			}
			if _, err := f.DB.ExecContext(t.Context(), "CREATE TABLE "+f.Table+" ("+test.columns+", embedding VECTOR(2) NOT NULL)"); err != nil {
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

func TestLiveMalformedMetadataFailsExplicitly(t *testing.T) {
	for _, test := range []struct{ name, encoded string }{
		{"empty", ""},
		{"malformed", `{"value":`},
		{"non_object", `[]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newNativeFixture(t)
			docs := sqlstoretest.Documents(t, []any{7})
			if err := f.Install(t.Context(), docs); err != nil {
				t.Fatal(err)
			}
			if _, err := f.DB.ExecContext(t.Context(), "UPDATE "+f.Table+" SET facts = ? WHERE id = ?", []byte(test.encoded), []byte(docs[0].ID)); err != nil {
				t.Fatal(err)
			}

			predicate := sqlstoretest.Predicate(t, `value == 7`)
			response, err := f.Read(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: f.Vector("query"), Options: vectorstore.SearchOptions{Filter: predicate}})
			if err == nil || !strings.Contains(err.Error(), "decode filter metadata") || response != nil {
				t.Fatalf("malformed metadata search = %#v, %v", response, err)
			}
			if deleteErr := f.Store.DeleteMatching(t.Context(), predicate, fixtureBudget()); deleteErr == nil || !strings.Contains(deleteErr.Error(), "decode filter metadata") {
				t.Fatalf("malformed metadata deletion = %v", deleteErr)
			}
			ids, err := f.IDs(t.Context())
			if err != nil || !slices.Equal(ids, []string{docs[0].ID}) || f.DB.Stats().InUse != 0 {
				t.Fatalf("malformed metadata changed effects: IDs %v, error %v, retained connections %d", ids, err, f.DB.Stats().InUse)
			}
			response, err = f.Read(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: f.Vector("query")})
			if err == nil || !strings.Contains(err.Error(), "metadata") || response != nil || f.DB.Stats().InUse != 0 {
				t.Fatalf("unfiltered malformed metadata search = %#v, %v; retained connections %d", response, err, f.DB.Stats().InUse)
			}
		})
	}
}

func TestLiveDefaultDatabaseAndIdentifierCase(t *testing.T) {
	f := newNativeFixture(t)
	driverConfig, err := mysql.ParseDSN(os.Getenv("SCOPE_TIDB_DSN"))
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

func TestLivePagedFilteringAndGlobalRanking(t *testing.T) {
	f := newNativeFixture(t)
	config := f.config(false)
	config.DistanceMetric = DistanceL2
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
	constraint := "CREATE TABLE " + f.schema + ".protected_document (id VARBINARY(3072) NOT NULL PRIMARY KEY, FOREIGN KEY(id) REFERENCES " + f.Table + "(id))"
	if _, execErr := f.DB.ExecContext(t.Context(), constraint); execErr != nil {
		t.Fatal(execErr)
	}
	if _, insertErr := f.DB.ExecContext(t.Context(), "INSERT INTO "+f.schema+".protected_document VALUES (?)", []byte("doc-1029")); insertErr != nil {
		t.Fatal(insertErr)
	}
	err = f.Store.DeleteMatching(t.Context(), predicate, fixtureBudget())
	var nativeErr *mysql.MySQLError
	if !errors.As(err, &nativeErr) || nativeErr.Number != 1451 {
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

type deletionBarrierConn struct {
	net.Conn
	table        string
	beforeDelete func() error
	once         sync.Once
	failure      error
}

func (d *deletionBarrierConn) Write(data []byte) (int, error) {
	const queryCommand, prepareCommand = 0x03, 0x16
	if len(data) > 5 && (data[4] == queryCommand || data[4] == prepareCommand) && bytes.HasPrefix(data[5:], []byte("DELETE FROM "+d.table+" ")) {
		d.once.Do(func() { d.failure = d.beforeDelete() })
		if d.failure != nil {
			return 0, d.failure
		}
	}
	return d.Conn.Write(data)
}

func TestLiveFilteredDeletionRejectsConcurrentMetadataChanges(t *testing.T) {
	for _, mode := range []string{"pessimistic", "optimistic"} {
		t.Run(mode, func(t *testing.T) {
			f := newNativeFixture(t)
			docs := make([]*document.Document, 1030)
			var want []string
			for index := range docs {
				facts, err := metadata.FromValues(map[string]any{"value": 7})
				if err != nil {
					t.Fatal(err)
				}
				docs[index] = &document.Document{ID: fmt.Sprintf("doc-%04d", index), Text: "filter conformance", Metadata: facts}
				want = append(want, docs[index].ID)
			}
			if err := f.Install(t.Context(), docs); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			driverConfig, err := mysql.ParseDSN(os.Getenv("SCOPE_TIDB_DSN"))
			if err != nil {
				t.Fatal(err)
			}
			if driverConfig.Params == nil {
				driverConfig.Params = make(map[string]string)
			}
			driverConfig.Params["tidb_txn_mode"] = "'" + mode + "'"
			changed := false
			driverConfig.DialFunc = func(dialContext context.Context, network, address string) (net.Conn, error) {
				connection, dialErr := new(net.Dialer).DialContext(dialContext, network, address)
				if dialErr != nil {
					return nil, dialErr
				}
				return &deletionBarrierConn{Conn: connection, table: f.Store.tableSQL(), beforeDelete: func() error {
					_, updateErr := f.DB.ExecContext(ctx, "UPDATE "+f.Table+" SET facts = ? WHERE id = ?", []byte(`{"value":"7"}`), []byte("doc-0600"))
					changed = updateErr == nil
					return updateErr
				}}, nil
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
			config := f.config(false)
			config.DB = db
			store, err := NewStore(ctx, config)
			if err != nil {
				t.Fatal(err)
			}
			err = store.DeleteMatching(ctx, sqlstoretest.Predicate(t, `value > 3`), fixtureBudget())
			if err == nil || !changed || db.Stats().InUse != 0 {
				t.Fatalf("changed metadata deletion = %v, writer ran %v, retained connections %d", err, changed, db.Stats().InUse)
			}
			ids, err := f.IDs(ctx)
			if err != nil || !slices.Equal(ids, want) {
				t.Fatalf("concurrent change committed partial deletion: %v, %v", ids, err)
			}
			var stored []byte
			if err := f.DB.QueryRowContext(ctx, "SELECT facts FROM "+f.Table+" WHERE id = ?", []byte("doc-0600")).Scan(&stored); err != nil || string(stored) != `{"value":"7"}` {
				t.Fatalf("concurrent writer was lost: metadata %s, error %v", stored, err)
			}
		})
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
