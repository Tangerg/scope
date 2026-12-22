package sqlstore_test

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore/sqlstoretest"
)

var mysqlNames = sqlstore.Names{Schema: "scope", Table: "docs", ID: "id", Content: "body", Metadata: "facts", Embedding: "vector"}

func mysqlTable(t *testing.T, catalog *sqlstoretest.MySQLCatalog) (sqlstore.MySQLTable, *sqlstoretest.Database) {
	t.Helper()
	database := &sqlstoretest.Database{Query: catalog.Query}
	return sqlstore.MySQLTable{DB: database.Open(t), Names: mysqlNames, Space: fixtureSpace, MetadataType: "JSON"}, database
}

func TestMySQLTableIsCreatedWithOneBinaryIdentityAndItsSpace(t *testing.T) {
	table, database := mysqlTable(t, nil)
	if err := table.Create(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"CREATE SCHEMA IF NOT EXISTS `scope`",
		fmt.Sprintf("CREATE TABLE IF NOT EXISTS `scope`.`docs` ( `id` VARBINARY(3072) NOT NULL PRIMARY KEY, `body` TEXT, `facts` JSON NOT NULL, `vector` VECTOR(3) NOT NULL ) ENGINE=InnoDB DEFAULT CHARACTER SET utf8mb4 COMMENT='%s'", fixtureSpace.StorageKey()),
	}
	if got := database.Take(); !slices.Equal(got, want) {
		t.Fatalf("sent %q", got)
	}
	table.Names.Schema = ""
	if err := table.Create(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	if got := database.Take(); len(got) != 1 || !strings.HasPrefix(got[0], "CREATE TABLE IF NOT EXISTS `docs` ") {
		t.Fatalf("unnamed schema sent %q", got)
	}
}

func TestMySQLTableReportsItsNativeShape(t *testing.T) {
	for _, test := range []struct {
		dataType string
		capacity int64
	}{{"tinytext", 255}, {"text", 65535}, {"mediumtext", 16777215}, {"longtext", 4294967295}} {
		catalog := sqlstoretest.NewMySQLCatalog(mysqlNames, fixtureSpace)
		catalog.Columns["body"] = sqlstoretest.MySQLText(test.dataType)
		catalog.Keys = [][]driver.Value{{"PRIMARY", "ID", int64(1), nil}}
		table, _ := mysqlTable(t, catalog)
		schema, err := table.Admit(t.Context())
		if err != nil || schema.ContentBytes != test.capacity || schema.Dimensions != 2 || schema.Engine != "InnoDB" || schema.Metadata.Nullable {
			t.Fatalf("%s: schema=%+v error=%v", test.dataType, schema, err)
		}
		if capacity, err := schema.Metadata.TextBytes(); err != nil || capacity != 4294967295 {
			t.Fatalf("metadata capacity = %d, %v", capacity, err)
		}
	}
}

func TestMySQLTableRejectsAnotherContract(t *testing.T) {
	failure := errors.New("native failure")
	for _, test := range []struct {
		name   string
		change func(*sqlstoretest.MySQLCatalog)
		cause  error
		want   string
	}{
		{name: "another space", cause: vectorstore.ErrIncompatibleSpace, change: func(c *sqlstoretest.MySQLCatalog) { c.Comment = "sv_other" }},
		{name: "catalog failure", cause: failure, change: func(c *sqlstoretest.MySQLCatalog) { c.Failure = failure }},
		{name: "missing column", want: `column "facts"`, change: func(c *sqlstoretest.MySQLCatalog) { delete(c.Columns, "facts") }},
		{name: "text ID", want: "VARBINARY(3072)", change: func(c *sqlstoretest.MySQLCatalog) { c.Columns["id"][0] = "varchar" }},
		{name: "short ID", want: "VARBINARY(3072)", change: func(c *sqlstoretest.MySQLCatalog) { c.Columns["id"][2] = int64(253) }},
		{name: "unbounded ID", want: "VARBINARY(3072)", change: func(c *sqlstoretest.MySQLCatalog) { c.Columns["id"][2] = nil }},
		{name: "nullable ID", want: "VARBINARY(3072)", change: func(c *sqlstoretest.MySQLCatalog) { c.Columns["id"][4] = int64(1) }},
		{name: "ID prefix key", want: "entire document ID", change: func(c *sqlstoretest.MySQLCatalog) { c.Keys[0][3] = int64(32) }},
		{name: "composite key", want: "entire document ID", change: func(c *sqlstoretest.MySQLCatalog) {
			c.Keys = append(c.Keys, []driver.Value{"PRIMARY", "body", int64(2), nil})
		}},
		{name: "another unique fact", want: "entire document ID", change: func(c *sqlstoretest.MySQLCatalog) {
			c.Keys = append(c.Keys, []driver.Value{"other", "body", int64(1), nil})
		}},
		{name: "no primary key", want: "sole primary key", change: func(c *sqlstoretest.MySQLCatalog) { c.Keys[0][0] = "other" }},
		{name: "character-bound content", want: "native TEXT type", change: func(c *sqlstoretest.MySQLCatalog) { c.Columns["body"][0] = "varchar" }},
		{name: "non-Unicode content", want: "utf8mb4", change: func(c *sqlstoretest.MySQLCatalog) { c.Columns["body"][3] = "latin1" }},
		{name: "binary content", want: "utf8mb4", change: func(c *sqlstoretest.MySQLCatalog) {
			c.Columns["body"] = []driver.Value{"blob", "blob", int64(65535), nil, int64(0)}
		}},
		{name: "variable vector", want: "fixed native vector width", change: func(c *sqlstoretest.MySQLCatalog) { c.Columns["vector"][1] = "vector" }},
		{name: "empty vector", want: "fixed native vector width", change: func(c *sqlstoretest.MySQLCatalog) { c.Columns["vector"][1] = "vector(0)" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			catalog := sqlstoretest.NewMySQLCatalog(mysqlNames, fixtureSpace)
			test.change(catalog)
			table, database := mysqlTable(t, catalog)
			_, err := table.Admit(t.Context())
			if err == nil || test.cause != nil && !errors.Is(err, test.cause) || !strings.Contains(err.Error(), test.want) || database.OpenReads != 0 {
				t.Fatalf("error=%v open=%d", err, database.OpenReads)
			}
		})
	}
}
