package sqlstoretest

import (
	"database/sql/driver"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

// MySQLCatalog answers the information_schema queries for one table of a
// MySQL-compatible database.
type MySQLCatalog struct {
	Engine  string
	Comment string
	// Columns holds the data type, column type, maximum length, character set,
	// and nullability of each column.
	Columns map[string][]driver.Value
	// Keys holds the index name, column, position, and prefix length of each
	// part of a unique key.
	Keys    [][]driver.Value
	Failure error
	// Rows answers every other query.
	Rows func(Statement) ([][]driver.Value, error)

	names sqlstore.Names
}

// NewMySQLCatalog describes a valid table with two dimensions.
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

// MySQLText describes a required utf8mb4 column of a TEXT type, with an
// inflated length as TiDB reports it.
func MySQLText(dataType string) []driver.Value {
	return []driver.Value{dataType, dataType, int64(1) << 40, "utf8mb4", int64(0)}
}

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
