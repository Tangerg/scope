package mariadb

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

const (
	// storedMetadataType is an alias of LONGTEXT that also checks its syntax.
	storedMetadataType    = "JSON"
	requiredStorageEngine = "InnoDB"
)

type table struct {
	sqlstore.MySQLTable
	metric DistanceMetric
}

func (t table) Bind(ctx context.Context) (sqlstore.Binding, error) {
	schema, err := t.Admit(ctx)
	if err != nil {
		return sqlstore.Binding{}, err
	}
	if schema.Engine != requiredStorageEngine {
		return sqlstore.Binding{}, fmt.Errorf("scan transactions require an %s table; rebuild the table", requiredStorageEngine)
	}
	metadataBytes, err := schema.Metadata.TextBytes()
	if err != nil {
		return sqlstore.Binding{}, err
	}
	if schema.Metadata.Nullable {
		return sqlstore.Binding{}, errors.New("metadata column must be NOT NULL, because absent metadata is stored as JSON null; rebuild the table")
	}
	return sqlstore.Binding{
		Dialect:       t.dialect(),
		Dimensions:    schema.Dimensions,
		IDBytes:       sqlstore.MySQLDocumentIDBytes,
		ContentBytes:  schema.ContentBytes,
		MetadataBytes: metadataBytes,
		CheckVector:   t.metric.checkVector,
		Score:         t.metric.score,
	}, nil
}

func (t table) dialect() sqlstore.Dialect {
	quoted := t.Quoted()
	return sqlstore.Dialect{
		Names: quoted,
		// The native vector index can omit existing rows after replacement.
		// Reading the primary table keeps that projection out of document
		// visibility, including tables provisioned externally with a vector index.
		Source:   quoted.QualifiedTable() + " FORCE INDEX(PRIMARY)",
		Distance: fmt.Sprintf("vec_distance_%s(%s, VEC_FromText(?))", t.metric, quoted.Embedding),
		Upsert:   t.Upsert("VEC_FromText(?)"),
		Limit:    "LIMIT %s",
		Ranking:  sqlstore.Isolation{Options: &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true}},
		Deletion: sqlstore.Isolation{Options: &sql.TxOptions{Isolation: sql.LevelSerializable}},
	}
}
