package oracle

import (
	"cmp"
	"context"
	"database/sql"
	"fmt"
	"strings"

	corevector "github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/sqlstore"
)

const contentCharacterSet = "AL32UTF8"

// Provider is the stable backend name for host-side attribution.
const Provider = "oracle"

const (
	DefaultTableName       = "VECTOR_STORE"
	DefaultIDColumn        = "ID"
	DefaultContentColumn   = "CONTENT"
	DefaultMetadataColumn  = "METADATA"
	DefaultEmbeddingColumn = "EMBEDDING"
	DefaultDistanceMetric  = DistanceCosine
)

// DistanceMetric values mirror Oracle's accepted VECTOR_DISTANCE tokens
// exactly so they can flow straight into the SQL.
type DistanceMetric string

const (
	DistanceCosine DistanceMetric = "COSINE"

	DistanceEuclidean DistanceMetric = "EUCLIDEAN"

	// DistanceDot is Oracle's negative inner-product distance, not a bounded
	// similarity.
	DistanceDot DistanceMetric = "DOT"
)

func (d DistanceMetric) Valid() bool {
	switch d {
	case DistanceCosine, DistanceEuclidean, DistanceDot:
		return true
	default:
		return false
	}
}

func (d DistanceMetric) String() string { return string(d) }

func (d DistanceMetric) score(distance float64) vectorstore.Score {
	switch d {
	case DistanceEuclidean:
		return vectorstore.ScoreFromDistance(distance)
	case DistanceDot:
		// Oracle defines VECTOR_DISTANCE(..., DOT) as the negative inner
		// product, not as a bounded similarity.
		return vectorstore.ScoreFromNegativeInnerProductDistance(distance)
	case DistanceCosine:
		fallthrough
	default:
		return vectorstore.ScoreFromCosineDistance(distance)
	}
}

// Cosine compares directions, and a zero vector has none; stored once, it
// would leave every cosine ranking of the table with an undefined distance.
func (d DistanceMetric) checkVector(vector corevector.Coordinates[float32]) error {
	if d == DistanceCosine {
		return vector.ValidateDirection()
	}
	return nil
}

type StoreConfig struct {
	// DB must be a *sql.DB built from github.com/sijms/go-ora/v3 pointed at
	// an Oracle 23ai instance.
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
		return fmt.Errorf("oracle: unsupported DistanceMetric %q", s.DistanceMetric)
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
		Provider:         Provider,
		DB:               s.DB,
		Names:            names,
		Table:            table{db: s.DB, names: names.Map(strings.ToUpper), space: s.Space, metric: s.DistanceMetric},
		Space:            s.Space,
		CreateDimensions: s.CreateDimensions,
	}
}

// NewStore creates the table when requested and admits the table the native
// catalog declares. The caller owns the database handle. An omitted schema is
// bound to the connection's current schema at construction.
func NewStore(ctx context.Context, config StoreConfig) (*sqlstore.Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	config.applyDefaults()
	if config.SchemaName == "" {
		if err := config.DB.QueryRowContext(ctx, "SELECT SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA') FROM DUAL").Scan(&config.SchemaName); err != nil {
			return nil, fmt.Errorf("oracle: read current schema: %w", err)
		}
	}
	if err := requireContentCharacterSet(ctx, config.DB); err != nil {
		return nil, err
	}
	return sqlstore.NewStore(ctx, config.store())
}

// CLOB uses the database character set. The driver can replace unsupported
// runes without an error, so the native binding must guarantee lossless UTF-8.
func requireContentCharacterSet(ctx context.Context, db *sql.DB) error {
	var characterSet string
	if err := db.QueryRowContext(ctx, `SELECT VALUE FROM NLS_DATABASE_PARAMETERS WHERE PARAMETER = 'NLS_CHARACTERSET'`).Scan(&characterSet); err != nil {
		return fmt.Errorf("oracle: read content character set: %w", err)
	}
	if characterSet != contentCharacterSet {
		return fmt.Errorf("oracle: CLOB content requires database character set %s; found %q", contentCharacterSet, characterSet)
	}
	return nil
}
