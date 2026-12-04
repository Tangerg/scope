package tidb

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

type identifierConnector struct{ connection *identifierConnection }

func (i identifierConnector) Connect(context.Context) (driver.Conn, error) { return i.connection, nil }
func (i identifierConnector) Driver() driver.Driver                        { return resultDriver{} }

type identifierConnection struct {
	t          *testing.T
	statements []string
}

func (i *identifierConnection) Prepare(statement string) (driver.Stmt, error) {
	i.statements = append(i.statements, statement)
	return &writeStmt{}, nil
}

func (i *identifierConnection) Close() error { return nil }

func (i *identifierConnection) Begin() (driver.Tx, error) {
	return i, nil
}

func (i *identifierConnection) Commit() error   { return nil }
func (i *identifierConnection) Rollback() error { return nil }

func (i *identifierConnection) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return i.Begin()
}

func (i *identifierConnection) ExecContext(_ context.Context, statement string, _ []driver.NamedValue) (driver.Result, error) {
	i.statements = append(i.statements, statement)
	return driver.RowsAffected(1), nil
}

func (i *identifierConnection) QueryContext(_ context.Context, statement string, args []driver.NamedValue) (driver.Rows, error) {
	rows := func(columns []string, values ...driver.Value) driver.Rows {
		return &resultRows{cols: columns, values: [][]driver.Value{values}}
	}
	switch {
	case strings.Contains(statement, "SELECT c.DATA_TYPE"):
		i.requireCatalogArguments(args, "schema", "table", "primary")
		return rows([]string{"DATA_TYPE", "CHARACTER_MAXIMUM_LENGTH", "IS_NULLABLE"}, "varbinary", int64(3072), "NO"), nil
	case strings.Contains(statement, "SELECT DATA_TYPE, IS_NULLABLE"):
		i.requireCatalogArguments(args, "schema", "table", "select")
		return rows([]string{"DATA_TYPE", "IS_NULLABLE"}, "longblob", "NO"), nil
	case strings.Contains(statement, "information_schema.STATISTICS"):
		i.requireCatalogArguments(args, "schema", "table")
		return rows([]string{"INDEX_NAME", "COLUMN_NAME", "SEQ_IN_INDEX", "SUB_PART"}, "PRIMARY", "primary", int64(1), nil), nil
	case strings.Contains(statement, "TABLE_COMMENT"):
		i.requireCatalogArguments(args, "schema", "table", "where", "from")
		return rows([]string{"marker", "shape", "contentType", "contentCharset"}, fixtureSpace.StorageKey(), "vector(2)", "text", "utf8mb4"), nil
	}
	i.statements = append(i.statements, statement)
	switch {
	case strings.Contains(statement, "SELECT CASE WHEN COUNT(*)"):
		return rows([]string{"allowed"}, int64(1)), nil
	case strings.Contains(statement, " AS distance "):
		return rows([]string{"id", "content", "metadata", "distance"}, []byte("one"), "content", []byte(`{"tenant":"alpha"}`), float64(0)), nil
	default:
		return rows([]string{"id", "metadata"}, []byte("one"), []byte(`{"tenant":"alpha"}`)), nil
	}
}

func (i *identifierConnection) requireCatalogArguments(args []driver.NamedValue, want ...string) {
	i.t.Helper()
	var got []string
	for _, arg := range args {
		value, ok := arg.Value.(string)
		if !ok {
			i.t.Fatalf("catalog argument is not a native name: %T", arg.Value)
		}
		got = append(got, value)
	}
	if !slices.Equal(got, want) {
		i.t.Fatalf("catalog names = %q, want %q", got, want)
	}
}

func (i *identifierConnection) assertStatements(want ...string) {
	i.t.Helper()
	got := make([]string, len(i.statements))
	for index, statement := range i.statements {
		got[index] = strings.Join(strings.Fields(statement), " ")
	}
	if !slices.Equal(got, want) {
		i.t.Fatalf("SQL statements:\n%q\nwant:\n%q", got, want)
	}
	i.statements = nil
}

func TestNewStoreRejectsOverlappingColumnRolesBeforeConnecting(t *testing.T) {
	db := sql.OpenDB(identifierConnector{connection: &identifierConnection{t: t}})
	t.Cleanup(func() { _ = db.Close() })
	for _, config := range []StoreConfig{
		{IDColumn: "Content"}, {IDColumn: "Metadata"}, {IDColumn: "Embedding"},
		{ContentColumn: "Metadata"}, {ContentColumn: "Embedding"}, {MetadataColumn: "Embedding"},
	} {
		config.DB, config.Space = db, fixtureSpace
		if err := config.Validate(); err == nil {
			t.Fatalf("column role overlaps a default: %+v", config)
		}
		if store, err := NewStore(t.Context(), config); err == nil || store != nil || db.Stats().OpenConnections != 0 {
			t.Fatalf("conflicting column roles reached storage: store=%v error=%v connections=%d", store, err, db.Stats().OpenConnections)
		}
	}
}

func TestConfiguredIdentifiersKeepCatalogAndSQLIdentity(t *testing.T) {
	for _, initialize := range []bool{false, true} {
		t.Run(fmt.Sprintf("initialize=%v", initialize), func(t *testing.T) {
			i := &identifierConnection{t: t}
			db := sql.OpenDB(identifierConnector{connection: i})
			t.Cleanup(func() {
				if err := db.Close(); err != nil {
					t.Error(err)
				}
			})
			config := StoreConfig{DB: db, SchemaName: "schema", TableName: "table", IDColumn: "primary", ContentColumn: "from", MetadataColumn: "select", EmbeddingColumn: "where", Space: fixtureSpace, CreateDimensions: creationWidth(initialize)}
			store, err := NewStore(t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			if initialize {
				i.assertStatements("CREATE SCHEMA IF NOT EXISTS `schema`", fmt.Sprintf("CREATE TABLE IF NOT EXISTS `schema`.`table` ( `primary` VARBINARY(3072) NOT NULL PRIMARY KEY, `from` TEXT, `select` LONGBLOB NOT NULL, `where` VECTOR(2) NOT NULL ) ENGINE=InnoDB DEFAULT CHARACTER SET utf8mb4 COMMENT='%s'", fixtureSpace.StorageKey()))
			} else {
				i.assertStatements()
			}
			const (
				upsertSQL         = "INSERT INTO `schema`.`table` (`primary`, `from`, `select`, `where`) VALUES (?, ?, ?, ?) ON DUPLICATE KEY UPDATE `from` = VALUES(`from`), `select` = VALUES(`select`), `where` = VALUES(`where`)"
				searchSQL         = "SELECT /*+ READ_FROM_STORAGE(TIKV[source]) */ `primary`, `from`, `select`, VEC_COSINE_DISTANCE(`where`, VEC_FROM_TEXT(?)) AS distance FROM `schema`.`table` AS source FORCE INDEX(PRIMARY) WHERE 1=1 ORDER BY distance ASC, `primary` ASC LIMIT ?"
				selectedSQL       = "SELECT /*+ READ_FROM_STORAGE(TIKV[source]) */ `primary`, `from`, `select`, VEC_COSINE_DISTANCE(`where`, VEC_FROM_TEXT(?)) AS distance FROM `schema`.`table` AS source FORCE INDEX(PRIMARY) WHERE 1=1 AND `primary` IN (?) ORDER BY distance ASC, `primary` ASC LIMIT ?"
				budgetSQL         = "SELECT CASE WHEN COUNT(*)<=? AND COALESCE(SUM(n),0)<=? THEN 1 ELSE 0 END FROM (SELECT OCTET_LENGTH(`primary`)+COALESCE(OCTET_LENGTH(`select`),0) AS n FROM `schema`.`table` LIMIT ?) AS bounded"
				pageSQL           = "SELECT `primary`, `select` FROM `schema`.`table` FORCE INDEX(PRIMARY) ORDER BY `primary` ASC LIMIT ?"
				deleteSQL         = "DELETE FROM `schema`.`table` WHERE `primary` IN (?)"
				deleteMatchingSQL = "DELETE FROM `schema`.`table` WHERE (`primary` = ? AND `select` = ?)"
			)
			if err := store.Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: "one", Text: "content"}})); err != nil {
				t.Fatal(err)
			}
			i.assertStatements(upsertSQL)
			query := &vectorstore.Query{Space: fixtureSpace, Values: []float64{1, 0}, Options: vectorstore.SearchOptions{TopK: 1}}
			if _, err := store.Query(t.Context(), query); err != nil {
				t.Fatal(err)
			}
			i.assertStatements(searchSQL)
			query.Options.Filter = filter.EQ("tenant", "alpha")
			if _, err := store.QueryByScan(t.Context(), query, fixtureBudget()); err != nil {
				t.Fatal(err)
			}
			i.assertStatements(budgetSQL, pageSQL, selectedSQL)
			if err := store.DeleteMatching(t.Context(), query.Options.Filter, fixtureBudget()); err != nil {
				t.Fatal(err)
			}
			i.assertStatements(budgetSQL, pageSQL, deleteMatchingSQL)
			if err := store.DeleteIDs(t.Context(), []string{"one"}); err != nil {
				t.Fatal(err)
			}
			i.assertStatements(deleteSQL)
		})
	}
}
