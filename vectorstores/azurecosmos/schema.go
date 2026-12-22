package azurecosmos

import (
	"fmt"

	"github.com/Azure/azure-sdk-for-go/sdk/data/azcosmos"

	"github.com/Tangerg/scope/core/vectorstore"
)

const (
	partitionKeyV1MaxBytes = 101
	partitionKeyV2MaxBytes = 2048
	nativeMaxDimensions    = 4096
)

type containerSchema struct {
	dimensions int
	function   azcosmos.VectorDistanceFunction
}

func newContainerSchema(properties *azcosmos.ContainerProperties, name, partition string) (containerSchema, error) {
	if properties == nil || properties.ID != name || properties.PartitionKeyDefinition.Kind != azcosmos.PartitionKeyKindHash || len(properties.PartitionKeyDefinition.Paths) != 1 || properties.PartitionKeyDefinition.Paths[0] != "/partition_key" || properties.VectorEmbeddingPolicy == nil {
		return containerSchema{}, fmt.Errorf("%w: native identity, Hash partition path /partition_key or vector policy is invalid", ErrIncompatibleContainer)
	}
	limit := partitionKeyV1MaxBytes
	switch properties.PartitionKeyDefinition.Version {
	case 0, 1:
	case 2:
		limit = partitionKeyV2MaxBytes
	default:
		return containerSchema{}, fmt.Errorf("%w: unsupported native Hash partition version", ErrIncompatibleContainer)
	}
	if len(partition) > limit {
		return containerSchema{}, fmt.Errorf("azurecosmos: partition key exceeds the native %d-byte limit", limit)
	}
	var found *azcosmos.VectorEmbedding
	for _, policy := range properties.VectorEmbeddingPolicy.VectorEmbeddings {
		if policy.Path != "/embedding" {
			continue
		}
		if found != nil {
			return containerSchema{}, fmt.Errorf("%w: duplicate /embedding policies", ErrIncompatibleContainer)
		}
		found = &policy
	}
	if found == nil || found.DataType != azcosmos.VectorDataTypeFloat32 || found.Dimensions < 1 || found.Dimensions > nativeMaxDimensions {
		return containerSchema{}, fmt.Errorf("%w: /embedding must declare float32 dimensions in [1,%d]", ErrIncompatibleContainer, nativeMaxDimensions)
	}
	switch found.DistanceFunction {
	case azcosmos.VectorDistanceFunctionCosine, azcosmos.VectorDistanceFunctionDotProduct, azcosmos.VectorDistanceFunctionEuclidean:
		return containerSchema{dimensions: int(found.Dimensions), function: found.DistanceFunction}, nil
	default:
		return containerSchema{}, fmt.Errorf("%w: native distance function %q is unsupported", ErrIncompatibleContainer, found.DistanceFunction)
	}
}

func (c containerSchema) narrow(values []float64) ([]float32, error) {
	narrowed, err := vectorstore.Narrow(values, c.dimensions)
	if err != nil {
		return nil, err
	}
	if c.function == azcosmos.VectorDistanceFunctionCosine {
		if err := vectorstore.RequireDirection(narrowed); err != nil {
			return nil, err
		}
	}
	return narrowed, nil
}

// score maps a native score totally; Core rejects the invalid ones it yields.
// Construction admits only the three functions, so cosine is the remaining case.
func (c containerSchema) score(raw float64) vectorstore.Score {
	switch c.function {
	case azcosmos.VectorDistanceFunctionDotProduct:
		return vectorstore.ScoreFromInnerProduct(raw)
	case azcosmos.VectorDistanceFunctionEuclidean:
		return vectorstore.ScoreFromDistance(raw)
	default:
		return vectorstore.ScoreFromCosineSimilarity(raw)
	}
}
