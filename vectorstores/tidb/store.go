package tidb

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"

	corevector "github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

const Provider = "tidb"

const (
	DefaultTableName       = "vector_store"
	DefaultIDColumn        = "id"
	DefaultContentColumn   = "content"
	DefaultMetadataColumn  = "metadata"
	DefaultEmbeddingColumn = "embedding"
	DefaultDistanceMetric  = DistanceCosine
)

type DistanceMetric string

const (
	DistanceCosine     DistanceMetric = "COSINE"
	DistanceL2         DistanceMetric = "L2"
	DistanceNegativeIP DistanceMetric = "NEGATIVE_INNER_PRODUCT"
)

func (d DistanceMetric) Valid() bool {
	switch d {
	case DistanceCosine, DistanceL2, DistanceNegativeIP:
		return true
	default:
		return false
	}
}

func (d DistanceMetric) String() string { return string(d) }

func (d DistanceMetric) function() string {
	switch d {
	case DistanceL2:
		return "VEC_L2_DISTANCE"
	case DistanceNegativeIP:
		return "VEC_NEGATIVE_INNER_PRODUCT"
	case DistanceCosine:
		fallthrough
	default:
		return "VEC_COSINE_DISTANCE"
	}
}

func (d DistanceMetric) score(distance float64) vectorstore.Score {
	switch d {
	case DistanceL2:
		return vectorstore.ScoreFromDistance(distance)
	case DistanceNegativeIP:
		return vectorstore.ScoreFromNegativeInnerProductDistance(distance)
	case DistanceCosine:
		fallthrough
	default:
		return vectorstore.ScoreFromCosineDistance(distance)
	}
}

func (d DistanceMetric) checkVector(vector corevector.Coordinates[float32]) error {
	if d != DistanceCosine {
		return nil
	}
	// TiDB adds the squares in float32, and a sum that overflows or underflows
	// gives a NULL distance.
	var squaredNorm float32
	for _, value := range vector {
		squaredNorm += value * value
	}
	if squaredNorm <= 0 || math.IsInf(float64(squaredNorm), 0) {
		return errors.New("cosine requires a finite positive float32 squared norm")
	}
	return nil
}

type StoreConfig struct {
	// DB uses the driver github.com/go-sql-driver/mysql. The server is TiDB 8.4
	// or later.
	DB *sql.DB

	// An empty SchemaName selects the current database of the connection.
	SchemaName      string
	TableName       string
	IDColumn        string
	ContentColumn   string
	MetadataColumn  string
	EmbeddingColumn string

	Space vectorstore.SpaceID

	DistanceMetric DistanceMetric

	CreateDimensions vectorstore.CreateDimensions
}

func (s StoreConfig) Validate() error {
	s.applyDefaults()
	if !s.DistanceMetric.Valid() {
		return fmt.Errorf("tidb: unsupported DistanceMetric %q", s.DistanceMetric)
	}
	return s.store().Validate()
}

func (s *StoreConfig) applyDefaults() {
	s.TableName = cmp.Or(s.TableName, DefaultTableName)
	s.IDColumn = cmp.Or(s.IDColumn, DefaultIDColumn)
	s.ContentColumn = cmp.Or(s.ContentColumn, DefaultContentColumn)
	s.MetadataColumn = cmp.Or(s.MetadataColumn, DefaultMetadataColumn)
	s.EmbeddingColumn = cmp.Or(s.EmbeddingColumn, DefaultEmbeddingColumn)
	s.DistanceMetric = cmp.Or(s.DistanceMetric, DefaultDistanceMetric)
}

func (s StoreConfig) store() sqlstore.StoreConfig {
	names := sqlstore.Names{
		Schema: s.SchemaName, Table: s.TableName,
		ID: s.IDColumn, Content: s.ContentColumn, Metadata: s.MetadataColumn, Embedding: s.EmbeddingColumn,
	}
	return sqlstore.StoreConfig{
		Provider: Provider,
		DB:       s.DB,
		Names:    names,
		Table: table{
			MySQLTable: sqlstore.MySQLTable{DB: s.DB, Names: names, Space: s.Space, MetadataType: storedMetadataType},
			metric:     s.DistanceMetric,
		},
		Space:            s.Space,
		CreateDimensions: s.CreateDimensions,
	}
}

func NewStore(ctx context.Context, config StoreConfig) (*sqlstore.Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	config.applyDefaults()
	return sqlstore.NewStore(ctx, config.store())
}
