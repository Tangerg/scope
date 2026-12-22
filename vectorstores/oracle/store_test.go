package oracle

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	oratypes "github.com/sijms/go-ora/v3/types"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore/sqlstoretest"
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

// catalog answers the dictionary views for one table, whose names are SQL
// keywords, so any unquoted name breaks a statement.
type catalog struct {
	characterSet driver.Value
	columns      map[string][]driver.Value
	constraints  [][]driver.Value
	indexes      [][]driver.Value
	vector       string
	markers      [][]driver.Value
}

func fixtureCatalog() *catalog {
	return &catalog{
		characterSet: "AL32UTF8",
		columns: map[string][]driver.Value{
			"PRIMARY": {"RAW", int64(2000), "N"},
			"FROM":    {"CLOB", int64(0), "N"},
			"SELECT":  {"BLOB", int64(0), "N"},
		},
		constraints: [][]driver.Value{{"P", "ENABLED", "VALIDATED", "PRIMARY", int64(1)}},
		indexes:     [][]driver.Value{{"PRIMARY", int64(1)}},
		vector:      "VECTOR(2, FLOAT32)",
		markers:     [][]driver.Value{{int64(1)}},
	}
}

func (c *catalog) query(statement sqlstoretest.Statement) ([][]driver.Value, error) {
	switch {
	case strings.Contains(statement.SQL, "CURRENT_SCHEMA"):
		return [][]driver.Value{{"SCHEMA"}}, nil
	case strings.Contains(statement.SQL, "NLS_CHARACTERSET"):
		return [][]driver.Value{{c.characterSet}}, nil
	case strings.Contains(statement.SQL, " AS distance "):
		return [][]driver.Value{{[]byte("one"), "content", []byte(`{"tenant":"alpha"}`), 0.0}}, nil
	case !strings.Contains(statement.SQL, " ALL_"):
		return [][]driver.Value{{[]byte("one"), []byte(`{"tenant":"alpha"}`)}}, nil
	}
	if statement.Args[0] != "SCHEMA" || statement.Args[1] != "TABLE" {
		return nil, fmt.Errorf("catalog read of another table: %v", statement.Args)
	}
	switch {
	case strings.Contains(statement.SQL, "ALL_TAB_COLUMNS"):
		if column := c.columns[statement.Args[2].(string)]; column != nil {
			return [][]driver.Value{column}, nil
		}
		return nil, nil
	case strings.Contains(statement.SQL, "ALL_CONS_COLUMNS"):
		return c.constraints, nil
	case strings.Contains(statement.SQL, "ALL_IND_COLUMNS"):
		return c.indexes, nil
	case strings.Contains(statement.SQL, "VECTOR_INFO") && statement.Args[2] == "WHERE":
		return [][]driver.Value{{c.vector}}, nil
	case strings.Contains(statement.SQL, "INSTR(CONSTRAINT_NAME") && statement.Args[3] == strings.ToUpper(fixtureSpace.StorageKey()):
		return c.markers, nil
	default:
		return nil, fmt.Errorf("unexpected catalog read: %v", statement)
	}
}

func fixtureConfig(db *sql.DB) StoreConfig {
	return StoreConfig{DB: db, SchemaName: "schema", TableName: "table", IDColumn: "primary", ContentColumn: "from", MetadataColumn: "select", EmbeddingColumn: "where", Space: fixtureSpace}
}

func TestStatementsQuoteConfiguredNames(t *testing.T) {
	database := &sqlstoretest.Database{Query: fixtureCatalog().query}
	config := fixtureConfig(database.Open(t))
	config.CreateDimensions = 2
	store, err := NewStore(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	const (
		upsertSQL    = `MERGE INTO "SCHEMA"."TABLE" tgt USING (SELECT :1 AS id, :2 AS content, :3 AS metadata, TO_VECTOR(:4, *, FLOAT32) AS embedding FROM dual) src ON (tgt."PRIMARY" = src.id) WHEN MATCHED THEN UPDATE SET tgt."FROM" = src.content, tgt."SELECT" = src.metadata, tgt."WHERE" = src.embedding WHEN NOT MATCHED THEN INSERT (tgt."PRIMARY", tgt."FROM", tgt."SELECT", tgt."WHERE") VALUES (src.id, src.content, src.metadata, src.embedding)`
		searchSQL    = `SELECT "PRIMARY", "FROM", "SELECT", VECTOR_DISTANCE("WHERE", TO_VECTOR(:1, *, FLOAT32), COSINE) AS distance FROM "SCHEMA"."TABLE" ORDER BY distance ASC, "PRIMARY" ASC FETCH FIRST :2 ROWS ONLY`
		selectedSQL  = `SELECT "PRIMARY", "FROM", "SELECT", VECTOR_DISTANCE("WHERE", TO_VECTOR(:1, *, FLOAT32), COSINE) AS distance FROM "SCHEMA"."TABLE" WHERE "PRIMARY" IN (:2) ORDER BY distance ASC, "PRIMARY" ASC FETCH FIRST :3 ROWS ONLY`
		pageSQL      = `SELECT "PRIMARY", "SELECT" FROM "SCHEMA"."TABLE" ORDER BY "PRIMARY" ASC FETCH FIRST :1 ROWS ONLY`
		deleteSQL    = `DELETE FROM "SCHEMA"."TABLE" WHERE "PRIMARY" IN (:1)`
		snapshotSQL  = "SET TRANSACTION ISOLATION LEVEL SERIALIZABLE"
		committedSQL = "SET TRANSACTION ISOLATION LEVEL READ COMMITTED"
		lockSQL      = `LOCK TABLE "SCHEMA"."TABLE" IN EXCLUSIVE MODE NOWAIT`
	)
	createSQL := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS "SCHEMA"."TABLE" ( "PRIMARY" RAW(2000) NOT NULL PRIMARY KEY, "FROM" CLOB NOT NULL, "SELECT" BLOB NOT NULL, "WHERE" VECTOR(2, FLOAT32) NOT NULL, CONSTRAINT "%s" CHECK (1=1) )`, strings.ToUpper(fixtureSpace.StorageKey()))
	if sent := database.Take(); !strings.Contains(sent[0], "NLS_CHARACTERSET") || sent[1] != createSQL {
		t.Fatalf("construction sent %q", sent)
	}
	query := &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector(""), Options: vectorstore.SearchOptions{TopK: 1}}
	filtered := &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector(""), Options: vectorstore.SearchOptions{TopK: 1, Filter: filter.EQ("tenant", "alpha")}}
	for _, test := range []struct {
		name string
		run  func() error
		want []string
	}{
		{"upsert", func() error {
			return store.Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: "one", Text: "content"}}))
		}, []string{upsertSQL}},
		{"query", func() error { _, err := store.Query(t.Context(), query); return err }, []string{searchSQL}},
		{"scan", func() error { _, err := store.QueryByScan(t.Context(), filtered, fixtureBudget()); return err }, []string{snapshotSQL, pageSQL, selectedSQL}},
		{"delete matching", func() error {
			return store.DeleteMatching(t.Context(), filtered.Options.Filter, fixtureBudget())
		}, []string{committedSQL, lockSQL, pageSQL, deleteSQL}},
		{"delete", func() error { return store.DeleteIDs(t.Context(), []string{"one"}) }, []string{deleteSQL}},
	} {
		if err := test.run(); err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if sent := database.Take(); !slices.Equal(sent, test.want) {
			t.Fatalf("%s sent:\n%q\nwant:\n%q", test.name, sent, test.want)
		}
	}
}

func TestNewStoreAdmitsOnlyItsOwnLosslessTable(t *testing.T) {
	for _, test := range []struct {
		name   string
		want   string
		change func(*catalog)
	}{
		{"single-byte database", "AL32UTF8", func(c *catalog) { c.characterSet = "WE8MSWIN1252" }},
		{"CESU-8 database", "AL32UTF8", func(c *catalog) { c.characterSet = "UTF8" }},
		{"text ID", "RAW(2000)", func(c *catalog) { c.columns["PRIMARY"][0] = "VARCHAR2" }},
		{"short ID", "RAW(2000)", func(c *catalog) { c.columns["PRIMARY"][1] = int64(64) }},
		{"missing ID", "document ID schema", func(c *catalog) { delete(c.columns, "PRIMARY") }},
		{"bounded content", "CLOB NOT NULL", func(c *catalog) { c.columns["FROM"][0] = "VARCHAR2" }},
		{"nullable content", "CLOB NOT NULL", func(c *catalog) { c.columns["FROM"][2] = "Y" }},
		{"JSON metadata", "BLOB NOT NULL", func(c *catalog) { c.columns["SELECT"][0] = "JSON" }},
		{"nullable metadata", "BLOB NOT NULL", func(c *catalog) { c.columns["SELECT"][2] = "Y" }},
		{"unvalidated key", "solely by its full ID", func(c *catalog) { c.constraints[0][2] = "NOT VALIDATED" }},
		{"another unique fact", "solely by its full ID", func(c *catalog) {
			c.constraints = append(c.constraints, []driver.Value{"U", "ENABLED", "VALIDATED", "FROM", int64(1)})
		}},
		{"no primary key", "sole primary key", func(c *catalog) { c.constraints[0][0] = "U" }},
		{"another unique index", "unique indexes", func(c *catalog) { c.indexes[0][0] = "SYS_NC00005$" }},
		{"variable vector", "dense FLOAT32", func(c *catalog) { c.vector = "VECTOR(*, *)" }},
		{"another space", vectorstore.ErrIncompatibleSpace.Error(), func(c *catalog) { c.markers = nil }},
	} {
		t.Run(test.name, func(t *testing.T) {
			catalog := fixtureCatalog()
			test.change(catalog)
			database := &sqlstoretest.Database{Query: catalog.query}
			store, err := NewStore(t.Context(), fixtureConfig(database.Open(t)))
			if store != nil || err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("store=%v error=%v", store, err)
			}
		})
	}
}

func TestOmittedSchemaBindsTheCurrentOne(t *testing.T) {
	database := &sqlstoretest.Database{Query: fixtureCatalog().query}
	config := fixtureConfig(database.Open(t))
	config.SchemaName = ""
	store, err := NewStore(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	database.Take()
	if err := store.DeleteIDs(t.Context(), []string{"one"}); err != nil {
		t.Fatal(err)
	}
	if sent := database.Take(); !slices.Equal(sent, []string{`DELETE FROM "SCHEMA"."TABLE" WHERE "PRIMARY" IN (:1)`}) {
		t.Fatalf("sent %q", sent)
	}
}

func TestRowsBindLargeObjects(t *testing.T) {
	database := &sqlstoretest.Database{Query: fixtureCatalog().query}
	store, err := NewStore(t.Context(), fixtureConfig(database.Open(t)))
	if err != nil {
		t.Fatal(err)
	}
	database.Take()
	if err := store.Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: "one", Text: "证据 😀"}})); err != nil {
		t.Fatal(err)
	}
	args := database.Sent[0].Args
	if _, isClob := args[1].(*oratypes.Clob); !isClob {
		t.Fatalf("content bound as %T", args[1])
	}
	if _, isBlob := args[2].(*oratypes.Blob); !isBlob {
		t.Fatalf("metadata bound as %T", args[2])
	}
}

func TestConfigurationIsRejectedBeforeConnecting(t *testing.T) {
	db := new(sqlstoretest.Database).Open(t)
	for _, test := range []struct {
		want   string
		config StoreConfig
	}{
		{"DB is required", StoreConfig{Space: fixtureSpace}},
		{"unsupported DistanceMetric", StoreConfig{DB: db, Space: fixtureSpace, DistanceMetric: "cosine"}},
		{"IDColumn and ContentColumn", StoreConfig{DB: db, Space: fixtureSpace, IDColumn: "Content"}},
		{"MetadataColumn and EmbeddingColumn", StoreConfig{DB: db, Space: fixtureSpace, MetadataColumn: "EMBEDDING"}},
	} {
		if err := test.config.Validate(); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("Validate = %v, want %s", err, test.want)
		}
		if store, err := NewStore(t.Context(), test.config); store != nil || err == nil || db.Stats().OpenConnections != 0 {
			t.Fatalf("%s: store=%v error=%v", test.want, store, err)
		}
	}
	if err := (StoreConfig{DB: db, Space: fixtureSpace}).Validate(); err != nil {
		t.Fatalf("defaults are invalid: %v", err)
	}
}

func TestMetricsScoreNearerHigher(t *testing.T) {
	for _, metric := range []DistanceMetric{DistanceCosine, DistanceEuclidean, DistanceDot} {
		if near, far := metric.score(0), metric.score(1); !metric.Valid() || near <= far {
			t.Fatalf("metric %s: valid=%v near=%v far=%v", metric, metric.Valid(), near, far)
		}
	}
}

func TestCosineRequiresADirection(t *testing.T) {
	zero := []float32{0, 0}
	if err := DistanceCosine.checkVector(zero); err == nil {
		t.Fatal("cosine accepted a zero vector")
	}
	for _, metric := range []DistanceMetric{DistanceEuclidean, DistanceDot} {
		if err := metric.checkVector(zero); err != nil {
			t.Fatalf("%s rejected a zero vector: %v", metric, err)
		}
	}
}
