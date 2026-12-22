package mariadb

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
const Provider = "mariadb"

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
	DistanceCosine DistanceMetric = "cosine"

	DistanceEuclidean DistanceMetric = "euclidean"
)

func (d DistanceMetric) Valid() bool {
	return d == DistanceCosine || d == DistanceEuclidean
}

func (d DistanceMetric) String() string { return string(d) }

func (d DistanceMetric) score(distance float64) vectorstore.Score {
	switch d {
	case DistanceEuclidean:
		return vectorstore.ScoreFromDistance(distance)
	case DistanceCosine:
		fallthrough
	default:
		return vectorstore.ScoreFromCosineDistance(distance)
	}
}

// VECTOR and VEC_FromText reject nonfinite float32 squared norms for every
// metric. Cosine also needs a positive norm for a defined distance.
func (d DistanceMetric) checkVector(vector corevector.Coordinates[float32]) error {
	var squaredNorm float32
	for _, value := range vector {
		squaredNorm += value * value
	}
	if math.IsInf(float64(squaredNorm), 0) {
		return errors.New("requires a finite float32 squared norm")
	}
	if d == DistanceCosine && squaredNorm == 0 {
		return errors.New("cosine requires a positive float32 squared norm")
	}
	return nil
}

type StoreConfig struct {
	// DB must be a *sql.DB built from the github.com/go-sql-driver/mysql
	// driver pointed at a MariaDB 11.7+ instance (or Enterprise Server
	// 11.4.5-3+) with vector support.
	DB *sql.DB

	SchemaName string

	TableName string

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
		return fmt.Errorf("mariadb: unsupported DistanceMetric %q", s.DistanceMetric)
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
