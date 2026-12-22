package oracle

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	oratypes "github.com/sijms/go-ora/v3/types"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

// The table shape this store creates and later admits.
const (
	documentIDBytes    = 2000
	documentIDType     = "RAW"
	contentColumnType  = "CLOB"
	metadataColumnType = "BLOB"
)

// table is the native table one configuration names. Its names carry the
// upper-case identity the catalog reports.
type table struct {
	db     *sql.DB
	names  sqlstore.Names
	space  vectorstore.SpaceID
	metric DistanceMetric
}

func quote(name string) string { return `"` + name + `"` }

func (t table) Create(ctx context.Context, dimensions int) error {
	quoted := t.names.Map(quote)
	statement := fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		%s %s(%d) NOT NULL PRIMARY KEY,
		%s %s NOT NULL,
		%s %s NOT NULL,
		%s VECTOR(%d, FLOAT32) NOT NULL,
CONSTRAINT %s CHECK (1=1)
	)`, quoted.QualifiedTable(),
		quoted.ID, documentIDType, documentIDBytes,
		quoted.Content, contentColumnType,
		quoted.Metadata, metadataColumnType,
		quoted.Embedding, dimensions, quote(strings.ToUpper(t.space.StorageKey())))
	if _, err := t.db.ExecContext(ctx, statement); err != nil {
		return fmt.Errorf("create table %s: %w", quoted.QualifiedTable(), err)
	}
	return nil
}

func (t table) Bind(ctx context.Context) (sqlstore.Binding, error) {
	if err := t.validateColumns(ctx); err != nil {
		return sqlstore.Binding{}, err
	}
	if err := t.requireIdentityConstraints(ctx); err != nil {
		return sqlstore.Binding{}, err
	}
	if err := t.requireIdentityIndexes(ctx); err != nil {
		return sqlstore.Binding{}, err
	}
	dimensions, err := t.readWidth(ctx)
	if err != nil {
		return sqlstore.Binding{}, err
	}
	return sqlstore.Binding{
		Dialect:     t.dialect(),
		Dimensions:  dimensions,
		IDBytes:     documentIDBytes,
		CheckVector: t.metric.checkVector,
		Score:       t.metric.score,
		EncodeRow:   encodeRow,
	}, nil
}

// encodeRow binds content and metadata as LOBs, because the driver limits plain
// string and byte parameters.
func encodeRow(ctx context.Context, content string, metadata []byte) (contentValue, metadataValue any, err error) {
	clob, err := oratypes.NewClob(nil, ctx, content, false)
	if err != nil {
		return nil, nil, err
	}
	blob, err := oratypes.NewBlob(nil, ctx, metadata)
	if err != nil {
		return nil, nil, err
	}
	return clob, blob, nil
}

// Oracle catalog vocabulary for the admitted table shape.
const (
	columnNotNullable       = "N"
	constraintStatusEnabled = "ENABLED"
	constraintValidated     = "VALIDATED"
	constraintPrimaryKey    = "P"
)

// catalogColumn is one column as ALL_TAB_COLUMNS reports it.
type catalogColumn struct {
	dataType string
	length   int
	nullable string
}

func (t table) readColumn(ctx context.Context, column string) (catalogColumn, error) {
	const query = "SELECT DATA_TYPE, DATA_LENGTH, NULLABLE FROM ALL_TAB_COLUMNS WHERE OWNER = :1 AND TABLE_NAME = :2 AND COLUMN_NAME = :3"
	var c catalogColumn
	err := t.db.QueryRowContext(ctx, query, t.names.Schema, t.names.Table, column).Scan(&c.dataType, &c.length, &c.nullable)
	return c, err
}

func (t table) validateColumns(ctx context.Context) error {
	id, err := t.readColumn(ctx, t.names.ID)
	if err != nil {
		return fmt.Errorf("read document ID schema: %w", err)
	}
	if id.dataType != documentIDType || id.length != documentIDBytes || id.nullable != columnNotNullable {
		return fmt.Errorf("document ID column must be %s(%d) NOT NULL; rebuild the table", documentIDType, documentIDBytes)
	}
	facts, err := t.readColumn(ctx, t.names.Metadata)
	if err != nil {
		return fmt.Errorf("read metadata schema: %w", err)
	}
	if facts.dataType != metadataColumnType || facts.nullable != columnNotNullable {
		return fmt.Errorf("metadata column must be %s NOT NULL to retain encoded JSON; rebuild the table", metadataColumnType)
	}
	content, err := t.readColumn(ctx, t.names.Content)
	if err != nil {
		return fmt.Errorf("read content schema: %w", err)
	}
	if content.dataType != contentColumnType || content.nullable != columnNotNullable {
		return fmt.Errorf("content column must be %s NOT NULL; rebuild the table", contentColumnType)
	}
	return nil
}

// requireIdentityConstraints admits only enabled, validated primary or unique
// constraints on the full ID, and requires the primary key among them.
func (t table) requireIdentityConstraints(ctx context.Context) (err error) {
	rows, err := t.db.QueryContext(ctx,
		"SELECT c.CONSTRAINT_TYPE, c.STATUS, c.VALIDATED, cc.COLUMN_NAME, cc.POSITION FROM ALL_CONSTRAINTS c JOIN ALL_CONS_COLUMNS cc ON cc.OWNER = c.OWNER AND cc.CONSTRAINT_NAME = c.CONSTRAINT_NAME WHERE c.OWNER = :1 AND c.TABLE_NAME = :2 AND c.CONSTRAINT_TYPE IN ('P', 'U')", t.names.Schema, t.names.Table)
	if err != nil {
		return fmt.Errorf("read document identity constraints: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	primary := false
	for rows.Next() {
		var kind, status, validated, column string
		var position int
		if err = rows.Scan(&kind, &status, &validated, &column, &position); err != nil {
			return fmt.Errorf("read document identity constraint: %w", err)
		}
		if column != t.names.ID || position != 1 || status != constraintStatusEnabled || validated != constraintValidated {
			return errors.New("uniqueness constraints must identify a document solely by its full ID; rebuild the table")
		}
		primary = primary || kind == constraintPrimaryKey
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("read document identity constraints: %w", err)
	}
	if !primary {
		return errors.New("document ID must be the sole primary key; rebuild the table")
	}
	return nil
}

func (t table) requireIdentityIndexes(ctx context.Context) (err error) {
	rows, err := t.db.QueryContext(ctx,
		"SELECT cc.COLUMN_NAME, cc.COLUMN_POSITION FROM ALL_INDEXES i JOIN ALL_IND_COLUMNS cc ON cc.INDEX_OWNER = i.OWNER AND cc.INDEX_NAME = i.INDEX_NAME WHERE i.TABLE_OWNER = :1 AND i.TABLE_NAME = :2 AND i.UNIQUENESS = 'UNIQUE'", t.names.Schema, t.names.Table)
	if err != nil {
		return fmt.Errorf("read document identity indexes: %w", err)
	}
	defer func() { err = errors.Join(err, rows.Close()) }()
	for rows.Next() {
		var column string
		var position int
		if err = rows.Scan(&column, &position); err != nil {
			return fmt.Errorf("read document identity index: %w", err)
		}
		if column != t.names.ID || position != 1 {
			return errors.New("unique indexes must identify a document solely by its full ID; rebuild the table")
		}
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("read document identity indexes: %w", err)
	}
	return nil
}

func (t table) readWidth(ctx context.Context) (int, error) {
	var shape string
	err := t.db.QueryRowContext(ctx, `SELECT VECTOR_INFO FROM ALL_TAB_COLS WHERE OWNER=:1 AND TABLE_NAME=:2 AND COLUMN_NAME=:3`, t.names.Schema, t.names.Table, t.names.Embedding).Scan(&shape)
	if err != nil {
		return 0, err
	}
	var found int
	const markerQuery = `SELECT COUNT(*) FROM ALL_CONSTRAINTS
 WHERE OWNER=:1 AND TABLE_NAME=:2 AND CONSTRAINT_TYPE='C' AND INSTR(CONSTRAINT_NAME,:3)=1
 HAVING MIN(CONSTRAINT_NAME)=:4`
	err = t.db.QueryRowContext(ctx, markerQuery, t.names.Schema, t.names.Table,
		strings.ToUpper(vectorstore.SpaceStorageKeyPrefix), strings.ToUpper(t.space.StorageKey())).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) || err == nil && found != 1 {
		return 0, vectorstore.ErrIncompatibleSpace
	}
	if err != nil {
		return 0, err
	}
	shape = strings.ToUpper(strings.ReplaceAll(shape, " ", ""))
	body, ok := strings.CutPrefix(shape, "VECTOR(")
	if !ok {
		return 0, errors.New("invalid VECTOR_INFO")
	}
	body, ok = strings.CutSuffix(body, ")")
	if !ok {
		return 0, errors.New("invalid VECTOR_INFO")
	}
	fields := strings.Split(body, ",")
	if len(fields) < 2 || len(fields) > 3 || fields[1] != "FLOAT32" || len(fields) == 3 && fields[2] != "DENSE" {
		return 0, errors.New("requires a fixed dense FLOAT32 vector")
	}
	dim, err := strconv.Atoi(fields[0])
	if err != nil || dim <= 0 {
		return 0, errors.New("invalid native vector width")
	}
	return dim, nil
}

func (t table) dialect() sqlstore.Dialect {
	quoted := t.names.Map(quote)
	return sqlstore.Dialect{
		Names:    quoted,
		Source:   quoted.QualifiedTable(),
		Distance: fmt.Sprintf("VECTOR_DISTANCE(%s, TO_VECTOR(:1, *, FLOAT32), %s)", quoted.Embedding, t.metric),
		Upsert: fmt.Sprintf(
			`MERGE INTO %[1]s tgt USING (SELECT :1 AS id, :2 AS content, :3 AS metadata, TO_VECTOR(:4, *, FLOAT32) AS embedding FROM dual) src `+
				`ON (tgt.%[2]s = src.id) `+
				`WHEN MATCHED THEN UPDATE SET tgt.%[3]s = src.content, tgt.%[4]s = src.metadata, tgt.%[5]s = src.embedding `+
				`WHEN NOT MATCHED THEN INSERT (tgt.%[2]s, tgt.%[3]s, tgt.%[4]s, tgt.%[5]s) VALUES (src.id, src.content, src.metadata, src.embedding)`,
			quoted.QualifiedTable(), quoted.ID, quoted.Content, quoted.Metadata, quoted.Embedding),
		ParameterPrefix: ":",
		Limit:           "FETCH FIRST %s ROWS ONLY",
		// go-ora cannot set isolation through TxOptions. A serializable query keeps
		// ranking on its snapshot. Deletion locks the table under READ COMMITTED to
		// avoid ORA-08177 conflicts on unchanged rows.
		Ranking: sqlstore.Isolation{Statements: []string{"SET TRANSACTION ISOLATION LEVEL SERIALIZABLE"}},
		Deletion: sqlstore.Isolation{Statements: []string{
			"SET TRANSACTION ISOLATION LEVEL READ COMMITTED",
			"LOCK TABLE " + quoted.QualifiedTable() + " IN EXCLUSIVE MODE NOWAIT",
		}},
	}
}
