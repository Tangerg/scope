package sqlstoretest

import (
	"database/sql/driver"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

// MySQLCatalog answers information_schema for one table of a MySQL-compatible
// database, so a test changes one declared fact at a time.
type MySQLCatalog struct {
	Engine  string
	Comment string
	// Columns hold the data type, column type, maximum length, character set,
	// and nullability of each column by name.
	Columns map[string][]driver.Value
	// Keys hold the index name, column, position, and prefix of each unique key
	// part.
	Keys [][]driver.Value
	// Failure fails every catalog read.
	Failure error
	// Rows answers statements that do not read the catalog.
	Rows func(Statement) ([][]driver.Value, error)

	names sqlstore.Names
}

// NewMySQLCatalog declares a valid two-dimensional table with TEXT content and
// JSON metadata.
func NewMySQLCatalog(names sqlstore.Names, space vectorstore.SpaceID) *MySQLCatalog {
	return &MySQLCatalog{
		Engine:  "InnoDB",
		Comment: space.StorageKey(),
		Columns: map[string][]driver.Value{
			names.ID:        {"varbinary", "varbinary(3072)", int64(3072), nil, int64(0)},
			names.Content:   MySQLText("text"),
			names.Metadata:  MySQLText("longtext"),
			names.Embedding: {"vector", "vector(2)", nil, nil, int64(0)},
		},
		Keys:  [][]driver.Value{{"PRIMARY", names.ID, int64(1), nil}},
		names: names,
	}
}

// MySQLText declares a required utf8mb4 column of one TEXT type. TiDB inflates
// its length, which must never be read as the capacity.
func MySQLText(dataType string) []driver.Value {
	return []driver.Value{dataType, dataType, int64(1) << 40, "utf8mb4", int64(0)}
}

// Query answers a Database.
func (m *MySQLCatalog) Query(statement Statement) ([][]driver.Value, error) {
	if !strings.Contains(statement.SQL, "information_schema") {
		return m.Rows(statement)
	}
	if m.Failure != nil {
		return nil, m.Failure
	}
	if len(statement.Args) < 2 || statement.Args[0] != m.names.Schema || statement.Args[1] != m.names.Table {
		return nil, fmt.Errorf("sqlstoretest: catalog read of another table: %v", statement.Args)
	}
	switch {
	case strings.Contains(statement.SQL, "information_schema.TABLES"):
		return [][]driver.Value{{m.Engine, m.Comment}}, nil
	case strings.Contains(statement.SQL, "information_schema.STATISTICS"):
		return m.Keys, nil
	case strings.Contains(statement.SQL, "information_schema.COLUMNS") && len(statement.Args) == 3:
		if column := m.Columns[statement.Args[2].(string)]; column != nil {
			return [][]driver.Value{column}, nil
		}
		return nil, nil
	default:
		return nil, fmt.Errorf("sqlstoretest: unexpected catalog read %q", statement.SQL)
	}
}
