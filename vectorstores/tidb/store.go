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

// Provider is the stable backend name for host-side attribution.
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

// The metric is a closed vocabulary because score direction and threshold
// semantics depend on it: the same raw number means "near" under one metric and
// "far" under another, so an unrecognized value must be rejected rather than
// guessed.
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
	// TiDB accumulates squared norms in float32. Finite, nonzero coordinates
	// can still underflow or overflow into NULL distances.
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
	// DB must be a *sql.DB built from github.com/go-sql-driver/mysql pointed
	// at a TiDB v8.4+ cluster.
	DB *sql.DB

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

// store expects applied defaults.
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

// NewStore creates the schema and table when requested and admits the table the
// native catalog declares. The caller owns the database handle.
func NewStore(ctx context.Context, config StoreConfig) (*sqlstore.Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	config.applyDefaults()
	return sqlstore.NewStore(ctx, config.store())
}
