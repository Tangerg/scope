package tidb

import (
	"database/sql"
	"database/sql/driver"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/document"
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
	catalog.Columns[fixtureNames.Metadata] = []driver.Value{"longblob", "longblob", int64(4294967295), nil, int64(0)}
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
		upsertSQL         = "INSERT INTO `schema`.`table` (`primary`, `from`, `select`, `where`) VALUES (?, ?, ?, ?) ON DUPLICATE KEY UPDATE `from` = VALUES(`from`), `select` = VALUES(`select`), `where` = VALUES(`where`)"
		searchSQL         = "SELECT /*+ READ_FROM_STORAGE(TIKV[source]) */ `primary`, `from`, `select`, VEC_COSINE_DISTANCE(`where`, VEC_FROM_TEXT(?)) AS distance FROM `schema`.`table` AS source FORCE INDEX(PRIMARY) ORDER BY distance ASC, `primary` ASC LIMIT ?"
		selectedSQL       = "SELECT /*+ READ_FROM_STORAGE(TIKV[source]) */ `primary`, `from`, `select`, VEC_COSINE_DISTANCE(`where`, VEC_FROM_TEXT(?)) AS distance FROM `schema`.`table` AS source FORCE INDEX(PRIMARY) WHERE `primary` IN (?) ORDER BY distance ASC, `primary` ASC LIMIT ?"
		pageSQL           = "SELECT /*+ READ_FROM_STORAGE(TIKV[source]) */ `primary`, `select` FROM `schema`.`table` AS source FORCE INDEX(PRIMARY) ORDER BY `primary` ASC LIMIT ?"
		deleteSQL         = "DELETE FROM `schema`.`table` WHERE `primary` IN (?)"
		deleteMatchingSQL = "DELETE FROM `schema`.`table` WHERE (`primary` = ? AND `select` = ?)"
	)
	createSQL := fmt.Sprintf("CREATE TABLE IF NOT EXISTS `schema`.`table` ( `primary` VARBINARY(3072) NOT NULL PRIMARY KEY, `from` TEXT, `select` LONGBLOB NOT NULL, `where` VECTOR(2) NOT NULL ) ENGINE=InnoDB DEFAULT CHARACTER SET utf8mb4 COMMENT='%s'", fixtureSpace.StorageKey())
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
	snapshot := sql.TxOptions{Isolation: sql.LevelRepeatableRead}
	if want := []sql.TxOptions{snapshot, snapshot}; !slices.Equal(database.Transactions, want) {
		t.Fatalf("transactions = %v", database.Transactions)
	}
}

func TestNewStoreRequiresMetadataThatKeepsItsEncoding(t *testing.T) {
	for _, metadata := range [][]driver.Value{
		{"json", "json", nil, nil, int64(0)},
		sqlstoretest.MySQLText("longtext"),
		{"longblob", "longblob", int64(4294967295), nil, int64(1)},
	} {
		catalog := fixtureCatalog()
		catalog.Columns[fixtureNames.Metadata] = metadata
		database := &sqlstoretest.Database{Query: catalog.Query}
		store, err := NewStore(t.Context(), fixtureConfig(database.Open(t)))
		if store != nil || err == nil || !strings.Contains(err.Error(), "LONGBLOB NOT NULL") {
			t.Fatalf("metadata %v: store=%v error=%v", metadata, store, err)
		}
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

func TestMetricsNameTheirFunctionAndScoreNearerHigher(t *testing.T) {
	for metric, function := range map[DistanceMetric]string{
		DistanceCosine:     "VEC_COSINE_DISTANCE",
		DistanceL2:         "VEC_L2_DISTANCE",
		DistanceNegativeIP: "VEC_NEGATIVE_INNER_PRODUCT",
	} {
		if !metric.Valid() || metric.function() != function {
			t.Fatalf("metric %q: valid=%v function=%q", metric, metric.Valid(), metric.function())
		}
		if near, far := metric.score(0), metric.score(1); near <= far {
			t.Fatalf("metric %s reversed distance: near %v, far %v", metric, near, far)
		}
	}
}

func TestCosineRequiresAFiniteNativeNorm(t *testing.T) {
	for _, test := range []struct {
		name     string
		metric   DistanceMetric
		values   []float64
		accepted bool
	}{
		{"nonzero", DistanceCosine, []float64{1, 0}, true},
		{"one coordinate underflows", DistanceCosine, []float64{1, math.SmallestNonzeroFloat64}, true},
		{"zero", DistanceCosine, []float64{0, math.Copysign(0, -1)}, false},
		{"float32 underflow", DistanceCosine, []float64{math.SmallestNonzeroFloat64, 0}, false},
		{"smallest float32 has zero square", DistanceCosine, []float64{math.SmallestNonzeroFloat32, 0}, false},
		{"square rounds to zero", DistanceCosine, []float64{math.Ldexp(1, -75), 0}, false},
		{"subnormal squared norm", DistanceCosine, []float64{math.Ldexp(1, -74), 0}, true},
		{"large finite squared norm", DistanceCosine, []float64{math.Ldexp(1, 63), math.Ldexp(1, 63)}, true},
		{"square overflow", DistanceCosine, []float64{math.Ldexp(1, 64), 0}, false},
		{"squared norm sum overflow", DistanceCosine, []float64{math.Ldexp(1.5, 63), math.Ldexp(1.5, 63)}, false},
		{"L2 zero", DistanceL2, []float64{0, 0}, true},
		{"inner product zero", DistanceNegativeIP, []float64{0, 0}, true},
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
