package s3vectors

import (
	"fmt"
	"slices"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3vectors/types"

	"github.com/Tangerg/scope/core/vectorstore"
)

const (
	classicMetadataBytes  = 40 * 1024
	enhancedMetadataBytes = 100 * 1024
)

type indexSchema struct {
	dimensions       int
	metric           types.DistanceMetric
	maxMetadataBytes int
}

// NonFilterableKeys returns the non-filterable metadata keys to create an index
// for space with.
func NonFilterableKeys(space vectorstore.SpaceID) []string {
	return []string{contentMetaKey, metadataMetaKey, space.StorageKey()}
}

func newIndexSchema(index *types.Index, space vectorstore.SpaceID) (indexSchema, error) {
	if index.DataType != types.DataTypeFloat32 || (index.DistanceMetric != types.DistanceMetricCosine && index.DistanceMetric != types.DistanceMetricEuclidean) {
		return indexSchema{}, fmt.Errorf("%w: index requires float32 data and a cosine or euclidean metric", ErrIncompatibleIndex)
	}
	var keys []string
	if index.MetadataConfiguration != nil {
		keys = slices.Sorted(slices.Values(index.MetadataConfiguration.NonFilterableMetadataKeys))
	}
	if !slices.Equal(keys, NonFilterableKeys(space)) {
		return indexSchema{}, fmt.Errorf("%w: index does not carry the required content and coordinate-space binding", ErrIncompatibleIndex)
	}
	schema := indexSchema{dimensions: int(aws.ToInt32(index.Dimension)), metric: index.DistanceMetric, maxMetadataBytes: classicMetadataBytes}
	if index.IndexMode == types.IndexModeEnhanced {
		schema.maxMetadataBytes = enhancedMetadataBytes
	}
	return schema, nil
}

func (i indexSchema) narrow(values []float64) ([]float32, error) {
	narrowed, err := vectorstore.Narrow(values, i.dimensions)
	if err != nil {
		return nil, err
	}
	if i.metric == types.DistanceMetricCosine {
		if err := vectorstore.RequireDirection(narrowed); err != nil {
			return nil, err
		}
	}
	return narrowed, nil
}

func (i indexSchema) score(distance float64) vectorstore.Score {
	if i.metric == types.DistanceMetricEuclidean {
		return vectorstore.ScoreFromDistance(distance)
	}
	return vectorstore.ScoreFromCosineDistance(distance)
}
