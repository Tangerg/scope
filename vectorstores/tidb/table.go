package tidb

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

// storedMetadataType keeps the encoded bytes; TiDB's JSON type rewrites numbers.
const storedMetadataType = "LONGBLOB"

type table struct {
	sqlstore.MySQLTable
	metric DistanceMetric
}

func (t table) Bind(ctx context.Context) (sqlstore.Binding, error) {
	schema, err := t.Admit(ctx)
	if err != nil {
		return sqlstore.Binding{}, err
	}
	if !strings.EqualFold(schema.Metadata.DataType, storedMetadataType) || schema.Metadata.Nullable {
		return sqlstore.Binding{}, fmt.Errorf("metadata column must be %s NOT NULL to retain encoded JSON; rebuild the table", storedMetadataType)
	}
	return sqlstore.Binding{
		Dialect:      t.dialect(),
		Dimensions:   schema.Dimensions,
		IDBytes:      sqlstore.MySQLDocumentIDBytes,
		ContentBytes: schema.ContentBytes,
		CheckVector:  t.metric.checkVector,
		Score:        t.metric.score,
	}, nil
}

func (t table) dialect() sqlstore.Dialect {
	quoted := t.Quoted()
	snapshot := sqlstore.Isolation{Options: &sql.TxOptions{Isolation: sql.LevelRepeatableRead}}
	return sqlstore.Dialect{
		Names: quoted,
		// TiFlash ANN ranking is approximate. The TiKV primary table and exact ID
		// ordering keep a search projection from changing document visibility.
		Source:   quoted.QualifiedTable() + " AS source FORCE INDEX(PRIMARY)",
		Hint:     "/*+ READ_FROM_STORAGE(TIKV[source]) */",
		Distance: fmt.Sprintf("%s(%s, VEC_FROM_TEXT(?))", t.metric.function(), quoted.Embedding),
		Upsert:   t.Upsert("?"),
		Limit:    "LIMIT %s",
		Ranking:  snapshot,
		Deletion: snapshot,
		// Repeatable read does not stop a concurrent writer from changing metadata
		// the scan already read.
		ConditionalDelete: true,
	}
}
