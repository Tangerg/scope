package sqlstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/Tangerg/scope/core/vectorstore"
)

const (
	// MySQLDocumentIDBytes is the longest index key of MySQL-compatible
	// databases, and so the longest document ID.
	MySQLDocumentIDBytes = 3072

	mysqlDocumentIDType = "VARBINARY"
	mysqlTextCharset    = "utf8mb4"
	mysqlCurrentSchema  = "COALESCE(NULLIF(?, ''), DATABASE())"
)

// MySQLTable creates and checks the table of a MySQL-compatible database. The
// document ID is its only key, and its comment holds the [vectorstore.SpaceID].
type MySQLTable struct {
	DB    *sql.DB
	Names Names
	Space vectorstore.SpaceID
	// MetadataType is the column type that Create gives the metadata.
	MetadataType string
}

// Quoted returns the names in backquotes.
func (m MySQLTable) Quoted() Names {
	return m.Names.Map(func(name string) string { return "`" + name + "`" })
}

func (m MySQLTable) Create(ctx context.Context, dimensions int) error {
	quoted := m.Quoted()
	if quoted.Schema != "" {
		if _, err := m.DB.ExecContext(ctx, "CREATE SCHEMA IF NOT EXISTS "+quoted.Schema); err != nil {
			return fmt.Errorf("create schema %s: %w", quoted.Schema, err)
		}
	}
	statement := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
	%s %s(%d) NOT NULL PRIMARY KEY,
	%s TEXT,
	%s %s NOT NULL,
	%s VECTOR(%d) NOT NULL
) ENGINE=InnoDB DEFAULT CHARACTER SET %s COMMENT='%s'`,
		quoted.QualifiedTable(),
		quoted.ID, mysqlDocumentIDType, MySQLDocumentIDBytes,
		quoted.Content,
		quoted.Metadata, m.MetadataType,
		quoted.Embedding, dimensions,
		mysqlTextCharset, m.Space.StorageKey())
	if _, err := m.DB.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("create table %s: %w", quoted.QualifiedTable(), err)
	}
	return nil
}

// Upsert returns the statement that writes a row. vector is the expression that
// decodes the vector parameter.
func (m MySQLTable) Upsert(vector string) string {
	quoted := m.Quoted()
	return fmt.Sprintf("INSERT INTO %[1]s (%[2]s, %[3]s, %[4]s, %[5]s) VALUES (?, ?, ?, %[6]s) "+
		"ON DUPLICATE KEY UPDATE %[3]s = VALUES(%[3]s), %[4]s = VALUES(%[4]s), %[5]s = VALUES(%[5]s)",
		quoted.QualifiedTable(), quoted.ID, quoted.Content, quoted.Metadata, quoted.Embedding, vector)
}

// MySQLSchema is what differs between the tables that [MySQLTable.Admit]
// accepts.
type MySQLSchema struct {
	Engine       string
	Dimensions   int
	ContentBytes int64
	Metadata     MySQLColumn
}

// Admit checks the table and returns what the adapter still has to check.
func (m MySQLTable) Admit(ctx context.Context) (MySQLSchema, error) {
	var schema MySQLSchema
	var marker string
	err := m.DB.QueryRowContext(ctx,
		"SELECT ENGINE, TABLE_COMMENT FROM information_schema.TABLES WHERE TABLE_SCHEMA = "+mysqlCurrentSchema+" AND TABLE_NAME = ?",
		m.Names.Schema, m.Names.Table).Scan(&schema.Engine, &marker)
	if err != nil {
		return MySQLSchema{}, fmt.Errorf("read table schema: %w", err)
	}
	if marker != m.Space.StorageKey() {
		return MySQLSchema{}, vectorstore.ErrIncompatibleSpace
	}
	id, err := m.column(ctx, m.Names.ID)
	if err != nil {
		return MySQLSchema{}, err
	}
	if !strings.EqualFold(id.DataType, mysqlDocumentIDType) || id.maxLength.Int64 != MySQLDocumentIDBytes || id.Nullable {
		return MySQLSchema{}, fmt.Errorf("document ID column must be %s(%d) NOT NULL; rebuild the table", mysqlDocumentIDType, MySQLDocumentIDBytes)
	}
	if err = m.requireIdentityKeys(ctx); err != nil {
		return MySQLSchema{}, err
	}
	content, err := m.column(ctx, m.Names.Content)
	if err != nil {
		return MySQLSchema{}, err
	}
	if schema.ContentBytes, err = content.TextBytes(); err != nil {
		return MySQLSchema{}, err
	}
	embedding, err := m.column(ctx, m.Names.Embedding)
	if err != nil {
		return MySQLSchema{}, err
	}
	if schema.Dimensions, err = embedding.vectorWidth(); err != nil {
		return MySQLSchema{}, err
	}
	schema.Metadata, err = m.column(ctx, m.Names.Metadata)
	return schema, err
}

func (m MySQLTable) column(ctx context.Context, name string) (MySQLColumn, error) {
	column := MySQLColumn{name: name}
	err := m.DB.QueryRowContext(ctx,
		"SELECT DATA_TYPE, COLUMN_TYPE, CHARACTER_MAXIMUM_LENGTH, CHARACTER_SET_NAME, IS_NULLABLE = 'YES' FROM information_schema.COLUMNS WHERE TABLE_SCHEMA = "+mysqlCurrentSchema+" AND TABLE_NAME = ? AND COLUMN_NAME = ?",
		m.Names.Schema, m.Names.Table, name).Scan(&column.DataType, &column.columnType, &column.maxLength, &column.charset, &column.Nullable)
	if err != nil {
		return MySQLColumn{}, fmt.Errorf("read schema of column %q: %w", name, err)
	}
	return column, nil
}

func (m MySQLTable) requireIdentityKeys(ctx context.Context) (err error) {
	const primaryKeyName = "PRIMARY"
	rows, err := m.DB.QueryContext(ctx,
		"SELECT INDEX_NAME, COLUMN_NAME, SEQ_IN_INDEX, SUB_PART FROM information_schema.STATISTICS WHERE TABLE_SCHEMA = "+mysqlCurrentSchema+" AND TABLE_NAME = ? AND NON_UNIQUE = 0",
		m.Names.Schema, m.Names.Table)
	if err != nil {
		return fmt.Errorf("read document identity constraints: %w", err)
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	primary := false
	for rows.Next() {
		var key, column string
		var ordinal int
		var prefix sql.NullInt64
		if err := rows.Scan(&key, &column, &ordinal, &prefix); err != nil {
			return fmt.Errorf("read document identity constraint: %w", err)
		}
		if !strings.EqualFold(column, m.Names.ID) || ordinal != 1 || prefix.Valid {
			return errors.New("unique constraints must use the entire document ID as their sole key; rebuild the table")
		}
		primary = primary || key == primaryKeyName
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read document identity constraints: %w", err)
	}
	if !primary {
		return errors.New("document ID must be the sole primary key; rebuild the table")
	}
	return nil
}

// MySQLColumn is a column as information_schema describes it.
type MySQLColumn struct {
	DataType string
	Nullable bool

	name       string
	columnType string
	maxLength  sql.NullInt64
	charset    sql.NullString
}

// TextBytes returns the capacity of a utf8mb4 column of a TEXT type, and an
// error for any other column. It goes by the type alone, because TiDB reports a
// larger CHARACTER_OCTET_LENGTH.
func (m MySQLColumn) TextBytes() (int64, error) {
	if m.charset.String != mysqlTextCharset {
		return 0, fmt.Errorf("column %q must store %s text; rebuild the table", m.name, mysqlTextCharset)
	}
	switch strings.ToLower(m.DataType) {
	case "tinytext":
		return 1<<8 - 1, nil
	case "text":
		return 1<<16 - 1, nil
	case "mediumtext":
		return 1<<24 - 1, nil
	case "longtext":
		return 1<<32 - 1, nil
	default:
		return 0, fmt.Errorf("column %q must use a native TEXT type, not %s; rebuild the table", m.name, m.DataType)
	}
}

func (m MySQLColumn) vectorWidth() (int, error) {
	width, fixed := strings.CutPrefix(strings.ToLower(m.columnType), "vector(")
	width, closed := strings.CutSuffix(width, ")")
	dimensions, err := strconv.Atoi(width)
	if !fixed || !closed || err != nil || dimensions <= 0 {
		return 0, fmt.Errorf("column %q has type %s, not a fixed native vector width", m.name, m.columnType)
	}
	return dimensions, nil
}
