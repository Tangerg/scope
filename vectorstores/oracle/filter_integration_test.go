//go:build integration

package oracle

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

	go_ora "github.com/sijms/go-ora/v3"
	"github.com/sijms/go-ora/v3/network"
	oratypes "github.com/sijms/go-ora/v3/types"

	"github.com/Tangerg/scope/core/document"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore/sqlstoretest"
)

type nativeFixture struct {
	sqlstoretest.Fixture[*Store]
}

func newNativeFixture(t *testing.T) *nativeFixture {
	t.Helper()
	dsn := os.Getenv("SCOPE_ORACLE_DSN")
	if dsn == "" {
		t.Fatal("SCOPE_ORACLE_DSN is required with -tags=integration")
	}
	db := sql.OpenDB(go_ora.NewConnector(dsn))
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	f := &nativeFixture{Fixture: sqlstoretest.Fixture[*Store]{DB: db, Table: "SCOPE_FILTER_" + strings.ToUpper(rand.Text()), Space: fixtureSpace, Budget: fixtureBudget(), Vector: fixtureVector}}

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DROP TABLE "+f.Table+" CASCADE CONSTRAINTS PURGE"); err != nil {
			var nativeErr *network.OracleError
			if !errors.As(err, &nativeErr) || nativeErr.ErrCode != 942 {
				t.Errorf("cleanup isolated table: %v", err)
			}
		}
	})
	var err error
	f.Store, err = NewStore(t.Context(), f.config(true))
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func (n *nativeFixture) config(initialize bool) StoreConfig {
	return StoreConfig{DB: n.DB, TableName: n.Table, MetadataColumn: "FACTS", Space: fixtureSpace, CreateDimensions: creationWidth(initialize)}
}

func TestLiveMetadataFilters(t *testing.T) {
	newNativeFixture(t).CheckFilters(t)
}

func TestLiveFilterSnapshot(t *testing.T) {
	nativeFilterSnapshot(t, newNativeFixture(t))
}

func TestLiveMetadataRetainsEncodedNumbers(t *testing.T) {
	f := newNativeFixture(t)
	for _, number := range []json.Number{"0.100000000000000000001", "1e400", "1e-400", "12345678901234567890123456789012345678901"} {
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

func TestLiveDocumentIdentity(t *testing.T) {
	newNativeFixture(t).CheckDocumentIdentity(t)
}

func TestLiveLargeLOBParametersAndNativeVectorWidth(t *testing.T) {
	f := newNativeFixture(t)
	if _, err := f.DB.ExecContext(t.Context(), "DROP TABLE "+f.Table+" PURGE"); err != nil {
		t.Fatal(err)
	}
	config := f.config(true)
	config.CreateDimensions = 1536
	f.Vector = func(string) []float64 {
		v := make([]float64, 1536)
		for i := range v {
			v[i] = 0.123456
		}
		return v
	}
	var err error
	f.Store, err = NewStore(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	config.CreateDimensions = 0
	f.Store, err = NewStore(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	facts, err := metadata.FromValues(map[string]any{"note": strings.Repeat("界", 20000)})
	if err != nil {
		t.Fatal(err)
	}
	doc := &document.Document{ID: "large", Text: strings.Repeat("界", 20000), Metadata: facts}
	if installErr := f.Install(t.Context(), []*document.Document{doc}); installErr != nil {
		t.Fatal(installErr)
	}
	response, err := f.Read(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: f.Vector("query")})
	if err != nil || response == nil || len(response.Results) != 1 {
		t.Fatalf("large native values = %#v, %v", response, err)
	}
	if got := response.Results[0].Document; got.ID != doc.ID || got.Text != doc.Text || !got.Metadata.Equal(doc.Metadata) {
		t.Fatal("LOB parameters lost document content or metadata")
	}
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
	tx, err := f.DB.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := f.Store.prepareFilterQuery(ctx, tx, budget); err != nil {
		t.Fatal(err)
	}
	if _, err := f.DB.ExecContext(ctx, "UPDATE "+f.Table+" SET FACTS = :1 WHERE ID = :2", nativeBlob(t, []byte(`{"value":"7"}`)), []byte(docs[0].ID)); err != nil {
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

func TestLiveIDLimitAndMetadataRoundTrip(t *testing.T) {
	newNativeFixture(t).CheckIDLimit(t, 2000)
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
			statement := "UPDATE " + f.Table + " SET FACTS = :1 WHERE ID = :2"
			args := []any{nativeBlob(t, []byte(test.encoded)), []byte(docs[0].ID)}
			if test.encoded == "" {
				statement = "UPDATE " + f.Table + " SET FACTS = EMPTY_BLOB() WHERE ID = :1"
				args = []any{[]byte(docs[0].ID)}
			}
			if _, err := f.DB.ExecContext(t.Context(), statement, args...); err != nil {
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

func TestLiveSchemaRejectsCompetingStorage(t *testing.T) {
	for _, test := range []struct{ name, columns, want string }{
		{"text_ID", "ID VARCHAR2(64) NOT NULL PRIMARY KEY, CONTENT CLOB NOT NULL, FACTS BLOB NOT NULL", "RAW(2000)"},
		{"short_ID", "ID RAW(64) NOT NULL PRIMARY KEY, CONTENT CLOB NOT NULL, FACTS BLOB NOT NULL", "RAW(2000)"},
		{"other_unique_fact", "ID RAW(2000) NOT NULL PRIMARY KEY, CONTENT CLOB NOT NULL, OTHER_KEY VARCHAR2(64) UNIQUE, FACTS BLOB NOT NULL", "solely by its full ID"},
		{"composite_primary_key", "ID RAW(2000) NOT NULL, CONTENT CLOB NOT NULL, OTHER_KEY VARCHAR2(64) NOT NULL, FACTS BLOB NOT NULL, PRIMARY KEY(ID, OTHER_KEY)", "solely by its full ID"},
		{"missing_primary_key", "ID RAW(2000) NOT NULL UNIQUE, CONTENT CLOB NOT NULL, FACTS BLOB NOT NULL", "sole primary key"},
		{"native_JSON_metadata", "ID RAW(2000) NOT NULL PRIMARY KEY, CONTENT CLOB NOT NULL, FACTS JSON NOT NULL", "BLOB NOT NULL"},
		{"nullable_metadata", "ID RAW(2000) NOT NULL PRIMARY KEY, CONTENT CLOB NOT NULL, FACTS BLOB", "BLOB NOT NULL"},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := newNativeFixture(t)
			if _, err := f.DB.ExecContext(t.Context(), "DROP TABLE "+f.Table+" PURGE"); err != nil {
				t.Fatal(err)
			}
			if _, err := f.DB.ExecContext(t.Context(), "CREATE TABLE "+f.Table+" ("+test.columns+", EMBEDDING VECTOR(2,FLOAT32) NOT NULL)"); err != nil {
				t.Fatal(err)
			}
			for _, initialize := range []bool{false, true} {
				if _, err := NewStore(t.Context(), f.config(initialize)); err == nil || !strings.Contains(err.Error(), test.want) {
					t.Fatalf("initialize %v: accepted competing storage: %v", initialize, err)
				}
			}
		})
	}
	t.Run("unique_index", func(t *testing.T) {
		f := newNativeFixture(t)
		if _, err := f.DB.ExecContext(t.Context(), "CREATE UNIQUE INDEX "+f.Table+"_OTHER ON "+f.Table+" (SUBSTR(ID, 1, 32))"); err != nil {
			t.Fatal(err)
		}
		for _, initialize := range []bool{false, true} {
			if _, err := NewStore(t.Context(), f.config(initialize)); err == nil || !strings.Contains(err.Error(), "unique indexes must identify") {
				t.Fatalf("initialize %v: accepted another identity index: %v", initialize, err)
			}
		}
	})
}

func TestLiveSchemaBindingAndConfiguredMetrics(t *testing.T) {
	f := newNativeFixture(t)
	f.DB.SetMaxOpenConns(1)
	var schema string
	if err := f.DB.QueryRowContext(t.Context(), "SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') FROM DUAL").Scan(&schema); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		metric DistanceMetric
		want   vectorstore.Score
	}{
		{DistanceCosine, 1},
		{DistanceEuclidean, 1},
		{DistanceDot, vectorstore.ScoreFromNegativeInnerProductDistance(-1)},
	} {
		config := f.config(false)
		config.SchemaName, config.DistanceMetric = strings.ToLower(schema), test.metric
		store, err := NewStore(t.Context(), config)
		if err != nil {
			t.Fatal(err)
		}
		if writeErr := store.Upsert(t.Context(), fixtureBatch(sqlstoretest.Documents(t, []any{7}))); writeErr != nil {
			t.Fatal(writeErr)
		}
		response, err := store.Query(t.Context(), &vectorstore.Query{Space: fixtureSpace, Values: f.Vector("query")})
		if err != nil || response == nil || len(response.Results) != 1 || response.Results[0].Score != test.want {
			t.Fatalf("native %s score = %#v, %v; want %v", test.metric, response, err, test.want)
		}
	}
	if _, err := f.DB.ExecContext(t.Context(), "ALTER SESSION SET CURRENT_SCHEMA = SYS"); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := f.DB.ExecContext(context.WithoutCancel(t.Context()), "ALTER SESSION SET CURRENT_SCHEMA = "+schema); err != nil {
			t.Error(err)
		}
	}()
	if err := f.Store.Upsert(t.Context(), f.Batch(sqlstoretest.Documents(t, []any{8}))); err != nil {
		t.Fatalf("construction did not bind the selected schema: %v", err)
	}
	if ids, err := f.Search(t.Context(), sqlstoretest.Predicate(t, `value == 8`), 1); err != nil || !slices.Equal(ids, []string{"doc-00"}) {
		t.Fatalf("changed session retargeted search: %v, %v", ids, err)
	}
}

func TestLivePagedValidationAndDeletionAreAtomic(t *testing.T) {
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
	child := f.Table + "_PROTECTED"
	if _, createErr := f.DB.ExecContext(t.Context(), "CREATE TABLE "+child+" (ID RAW(2000) PRIMARY KEY REFERENCES "+f.Table+"(ID))"); createErr != nil {
		t.Fatal(createErr)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		if _, dropErr := f.DB.ExecContext(ctx, "DROP TABLE "+child+" PURGE"); dropErr != nil {
			t.Error(dropErr)
		}
	})
	if _, insertErr := f.DB.ExecContext(t.Context(), "INSERT INTO "+child+" VALUES (:1)", []byte("doc-1029")); insertErr != nil {
		t.Fatal(insertErr)
	}
	err = f.Store.DeleteMatching(t.Context(), predicate, fixtureBudget())
	var nativeErr *network.OracleError
	if !errors.As(err, &nativeErr) || nativeErr.ErrCode != 2292 {
		t.Fatalf("last-page failure = %v, want native constraint rejection", err)
	}
	ids, err = f.IDs(t.Context())
	if err != nil || !slices.Equal(ids, want) || f.DB.Stats().InUse != 0 {
		t.Fatalf("failed last page committed earlier deletion: %v, %v; retained connections %d", ids, err, f.DB.Stats().InUse)
	}
}

type deletionBarrierDialer struct {
	statement    []byte
	beforeDelete func() error
}

func (d deletionBarrierDialer) DialContext(ctx context.Context, protocol, address string) (net.Conn, error) {
	connection, err := new(net.Dialer).DialContext(ctx, protocol, address)
	if err != nil {
		return nil, err
	}
	return &deletionBarrierConn{Conn: connection, statement: d.statement, beforeDelete: d.beforeDelete}, nil
}

type deletionBarrierConn struct {
	net.Conn
	statement    []byte
	beforeDelete func() error
	once         sync.Once
	failure      error
}

func (d *deletionBarrierConn) Write(data []byte) (int, error) {
	if bytes.Contains(data, d.statement) {
		d.once.Do(func() { d.failure = d.beforeDelete() })
		if d.failure != nil {
			return 0, d.failure
		}
	}
	return d.Conn.Write(data)
}

func TestLiveFilteredDeletionLocksConcurrentWriters(t *testing.T) {
	f := newNativeFixture(t)
	docs := sqlstoretest.Documents(t, []any{7, 7, 7})
	if err := f.Install(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	connector := go_ora.NewConnector(os.Getenv("SCOPE_ORACLE_DSN")).(*go_ora.OracleConnector)
	blocked, changed := false, false
	connector.Dialer(deletionBarrierDialer{statement: []byte("DELETE FROM " + f.Store.tableSQL() + " WHERE "), beforeDelete: func() (err error) {
		writer, err := f.DB.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() {
			if rollbackErr := writer.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
				err = errors.Join(err, rollbackErr)
			}
		}()
		var id []byte
		err = writer.QueryRowContext(ctx, "SELECT ID FROM "+f.Table+" WHERE ID = :1 FOR UPDATE NOWAIT", []byte(docs[0].ID)).Scan(&id)
		var nativeErr *network.OracleError
		if errors.As(err, &nativeErr) && nativeErr.ErrCode == 54 {
			blocked = true
			return nil
		}
		if err != nil {
			return err
		}
		if _, err = writer.ExecContext(ctx, "UPDATE "+f.Table+" SET FACTS = :1 WHERE ID = :2", nativeBlob(t, []byte(`{"value":"7"}`)), []byte(docs[0].ID)); err != nil {
			return err
		}
		err = writer.Commit()
		changed = err == nil
		return err
	}})
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	config := f.config(false)
	config.DB = db
	store, err := NewStore(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	err = store.DeleteMatching(ctx, sqlstoretest.Predicate(t, `value > 3`), fixtureBudget())
	if err != nil || !blocked || changed || db.Stats().InUse != 0 {
		t.Fatalf("filtered deletion = %v, writer blocked %v, writer changed metadata %v, retained connections %d", err, blocked, changed, db.Stats().InUse)
	}
	ids, err := f.IDs(ctx)
	if err != nil || len(ids) != 0 {
		t.Fatalf("locked deletion left %v, %v", ids, err)
	}
}

func TestLiveFilteredDeletionRejectsBusyTable(t *testing.T) {
	f := newNativeFixture(t)
	docs := sqlstoretest.Documents(t, []any{7, 7, 7})
	if err := f.Install(t.Context(), docs); err != nil {
		t.Fatal(err)
	}
	writer, err := f.DB.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if rollbackErr := writer.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			t.Error(rollbackErr)
		}
	}()
	if _, lockErr := writer.ExecContext(t.Context(), "LOCK TABLE "+f.Table+" IN EXCLUSIVE MODE"); lockErr != nil {
		t.Fatal(lockErr)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	predicate := sqlstoretest.Predicate(t, `value > 3`)
	err = f.Store.DeleteMatching(ctx, predicate, fixtureBudget())
	var nativeErr *network.OracleError
	if !errors.As(err, &nativeErr) || nativeErr.ErrCode != 54 || ctx.Err() != nil || f.DB.Stats().InUse != 1 {
		t.Fatalf("busy table deletion = %v, context %v, retained connections %d", err, ctx.Err(), f.DB.Stats().InUse)
	}
	canceled, stop := context.WithCancel(t.Context())
	stop()
	if deleteErr := f.Store.DeleteMatching(canceled, predicate, fixtureBudget()); !errors.Is(deleteErr, context.Canceled) || f.DB.Stats().InUse != 1 {
		t.Fatalf("canceled deletion = %v, retained connections %d", deleteErr, f.DB.Stats().InUse)
	}
	if rollbackErr := writer.Rollback(); rollbackErr != nil {
		t.Fatal(rollbackErr)
	}
	ids, err := f.IDs(t.Context())
	if err != nil || !slices.Equal(ids, []string{docs[0].ID, docs[1].ID, docs[2].ID}) {
		t.Fatalf("rejected deletion changed %v, %v", ids, err)
	}
	if deleteErr := f.Store.DeleteMatching(t.Context(), predicate, fixtureBudget()); deleteErr != nil {
		t.Fatalf("rejected transaction retained its lock: %v", deleteErr)
	}
	ids, err = f.IDs(t.Context())
	if err != nil || len(ids) != 0 || f.DB.Stats().InUse != 0 {
		t.Fatalf("subsequent deletion = %v, %v, retained connections %d", ids, err, f.DB.Stats().InUse)
	}
}

func nativeBlob(t *testing.T, value []byte) *oratypes.Blob {
	t.Helper()
	result, err := oratypes.NewBlob(nil, t.Context(), value)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestLiveSpaceAndSourceBudget(t *testing.T) {
	f := newNativeFixture(t)
	config := f.config(false)
	config.Space = "another-space-same-width"
	if st, err := NewStore(t.Context(), config); st != nil || !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Fatalf("rebound foreign space: %v, %v", st, err)
	}
	f.CheckSourceBudget(t, "SELECT SUM(UTL_RAW.LENGTH(ID)+COALESCE(DBMS_LOB.GETLENGTH(FACTS),0)) FROM "+f.Table)
}
