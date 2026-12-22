package mariadb

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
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

// The fixture names its table and columns after SQL keywords, so any
// unquoted name breaks a statement.
var fixtureNames = sqlstore.Names{Schema: "schema", Table: "table", ID: "primary", Content: "from", Metadata: "select", Embedding: "where"}

func fixtureCatalog() *sqlstoretest.MySQLCatalog {
	catalog := sqlstoretest.NewMySQLCatalog(fixtureNames, fixtureSpace)
	catalog.Rows = func(statement sqlstoretest.Statement) ([][]driver.Value, error) {
		row := []driver.Value{[]byte("one"), []byte(`{"tenant":"alpha"}`)}
		if strings.Contains(statement.SQL, " AS distance ") {
			row = []driver.Value{row[0], "content", row[1], 0.0}
		}
		return [][]driver.Value{row}, nil
	}
	return catalog
}

func fixtureConfig(db *sql.DB) StoreConfig {
	return StoreConfig{DB: db, SchemaName: "schema", TableName: "table", IDColumn: "primary", ContentColumn: "from", MetadataColumn: "select", EmbeddingColumn: "where", Space: fixtureSpace}
}

func TestStatementsQuoteConfiguredNames(t *testing.T) {
	database := &sqlstoretest.Database{Query: fixtureCatalog().Query}
	config := fixtureConfig(database.Open(t))
	config.CreateDimensions = 2
	store, err := NewStore(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	const (
		upsertSQL         = "INSERT INTO `schema`.`table` (`primary`, `from`, `select`, `where`) VALUES (?, ?, ?, VEC_FromText(?)) ON DUPLICATE KEY UPDATE `from` = VALUES(`from`), `select` = VALUES(`select`), `where` = VALUES(`where`)"
		searchSQL         = "SELECT `primary`, `from`, `select`, vec_distance_cosine(`where`, VEC_FromText(?)) AS distance FROM `schema`.`table` FORCE INDEX(PRIMARY) ORDER BY distance ASC, `primary` ASC LIMIT ?"
		selectedSQL       = "SELECT `primary`, `from`, `select`, vec_distance_cosine(`where`, VEC_FromText(?)) AS distance FROM `schema`.`table` FORCE INDEX(PRIMARY) WHERE `primary` IN (?) ORDER BY distance ASC, `primary` ASC LIMIT ?"
		pageSQL           = "SELECT `primary`, `select` FROM `schema`.`table` FORCE INDEX(PRIMARY) ORDER BY `primary` ASC LIMIT ?"
		deleteSQL         = "DELETE FROM `schema`.`table` WHERE `primary` IN (?)"
		deleteMatchingSQL = "DELETE FROM `schema`.`table` WHERE `primary` IN (?)"
	)
	createSQL := fmt.Sprintf("CREATE TABLE IF NOT EXISTS `schema`.`table` ( `primary` VARBINARY(3072) NOT NULL PRIMARY KEY, `from` TEXT, `select` JSON NOT NULL, `where` VECTOR(2) NOT NULL ) ENGINE=InnoDB DEFAULT CHARACTER SET utf8mb4 COMMENT='%s'", fixtureSpace.StorageKey())
	if sent := database.Take(); !slices.Equal(sent[:2], []string{"CREATE SCHEMA IF NOT EXISTS `schema`", createSQL}) {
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
		{"scan", func() error { _, err := store.QueryByScan(t.Context(), filtered, fixtureBudget()); return err }, []string{pageSQL, selectedSQL}},
		{"delete matching", func() error {
			return store.DeleteMatching(t.Context(), filtered.Options.Filter, fixtureBudget())
		}, []string{pageSQL, deleteMatchingSQL}},
		{"delete", func() error { return store.DeleteIDs(t.Context(), []string{"one"}) }, []string{deleteSQL}},
	} {
		if err := test.run(); err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if sent := database.Take(); !slices.Equal(sent, test.want) {
			t.Fatalf("%s sent:\n%q\nwant:\n%q", test.name, sent, test.want)
		}
	}
	if want := []sql.TxOptions{{Isolation: sql.LevelRepeatableRead, ReadOnly: true}, {Isolation: sql.LevelSerializable}}; !slices.Equal(database.Transactions, want) {
		t.Fatalf("transactions = %v", database.Transactions)
	}
}

func TestNewStoreRequiresTransactionalStorageAndBoundedMetadata(t *testing.T) {
	for _, test := range []struct {
		want   string
		change func(*sqlstoretest.MySQLCatalog)
	}{
		{"InnoDB", func(c *sqlstoretest.MySQLCatalog) { c.Engine = "MyISAM" }},
		{"native TEXT type", func(c *sqlstoretest.MySQLCatalog) { c.Columns["select"][0] = "varchar" }},
		{"utf8mb4", func(c *sqlstoretest.MySQLCatalog) { c.Columns["select"][3] = "latin1" }},
		{"NOT NULL", func(c *sqlstoretest.MySQLCatalog) { c.Columns["select"][4] = int64(1) }},
	} {
		catalog := fixtureCatalog()
		test.change(catalog)
		database := &sqlstoretest.Database{Query: catalog.Query}
		store, err := NewStore(t.Context(), fixtureConfig(database.Open(t)))
		if store != nil || err == nil || !strings.Contains(err.Error(), test.want) {
			t.Fatalf("want %s: store=%v error=%v", test.want, store, err)
		}
	}
}

func TestMetadataIsBoundedByItsEncodedBytes(t *testing.T) {
	catalog := fixtureCatalog()
	catalog.Columns[fixtureNames.Metadata] = sqlstoretest.MySQLText("tinytext")
	database := &sqlstoretest.Database{Query: catalog.Query}
	store, err := NewStore(t.Context(), fixtureConfig(database.Open(t)))
	if err != nil {
		t.Fatal(err)
	}
	database.Take()
	for _, test := range []struct {
		value    string
		accepted bool
	}{
		{strings.Repeat("x", 243), true},
		{strings.Repeat("x", 244), false},
		{strings.Repeat("界", 81), true},
		{strings.Repeat(`"`, 122), false},
	} {
		var facts metadata.Map
		if err := facts.Set("value", test.value); err != nil {
			t.Fatal(err)
		}
		docs := []*document.Document{{ID: "first", Text: "valid"}, {ID: "last", Text: "text", Metadata: facts}}
		err := store.Upsert(t.Context(), fixtureBatch(docs))
		if test.accepted && err != nil || !test.accepted && (!errors.Is(err, vectorstore.ErrInvalidDocument) || len(database.Take()) != 0) {
			t.Fatalf("%d bytes: %v", len(test.value), err)
		}
		database.Take()
	}
}

func TestConfigurationIsRejectedBeforeConnecting(t *testing.T) {
	db := new(sqlstoretest.Database).Open(t)
	for _, test := range []struct {
		want   string
		config StoreConfig
	}{
		{"DB is required", StoreConfig{Space: fixtureSpace}},
		{"unsupported DistanceMetric", StoreConfig{DB: db, Space: fixtureSpace, DistanceMetric: "COSINE"}},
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
	for _, metric := range []DistanceMetric{DistanceCosine, DistanceEuclidean} {
		if near, far := metric.score(0), metric.score(1); !metric.Valid() || near <= far {
			t.Fatalf("metric %s: valid=%v near=%v far=%v", metric, metric.Valid(), near, far)
		}
	}
}

func TestEveryMetricRequiresAFiniteNativeNorm(t *testing.T) {
	for _, test := range []struct {
		name     string
		metric   DistanceMetric
		values   []float64
		accepted bool
	}{
		{"cosine unit", DistanceCosine, []float64{1, 0}, true},
		{"cosine one coordinate underflows", DistanceCosine, []float64{1, math.SmallestNonzeroFloat64}, true},
		{"cosine subnormal squared norm", DistanceCosine, []float64{math.Ldexp(1, -74), 0}, true},
		{"cosine large finite squared norm", DistanceCosine, []float64{math.Ldexp(1, 63), math.Ldexp(1, 63)}, true},
		{"cosine zero", DistanceCosine, []float64{0, math.Copysign(0, -1)}, false},
		{"cosine narrowed zero", DistanceCosine, []float64{math.SmallestNonzeroFloat64, 0}, false},
		{"cosine nonzero with zero square", DistanceCosine, []float64{math.SmallestNonzeroFloat32, 0}, false},
		{"cosine square overflow", DistanceCosine, []float64{1e20, 0}, false},
		{"euclidean zero", DistanceEuclidean, []float64{0, 0}, true},
		{"euclidean square overflow", DistanceEuclidean, []float64{1e20, 0}, false},
		{"euclidean squared norm overflow", DistanceEuclidean, []float64{math.Ldexp(1.5, 63), math.Ldexp(1.5, 63)}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			narrowed, err := vectorstore.Narrow(test.values, len(test.values))
			if err != nil {
				t.Fatal(err)
			}
			if err := test.metric.checkVector(narrowed); (err == nil) != test.accepted {
				t.Fatalf("error = %v", err)
			}
		})
	}
}
