package typesense

const (
	fieldID        = "id"
	fieldContent   = "content"
	fieldMetadata  = "metadata"
	fieldEmbedding = "embedding"

	returnedFields   = fieldID + "," + fieldContent + "," + fieldMetadata
	membershipFields = fieldID + "," + fieldMetadata

	fieldTypeString     = "string"
	fieldTypeFloatArray = "float[]"
	distanceCosine      = "cosine"

	wildcardQuery = "*"
	mediaTypeJSON = "application/json"
	// The Typesense client sends an import with this media type.
	importMediaType = "application/octet-stream"

	vectorQueryStart     = ":(["
	vectorQueryNeighbors = "], k: "
	vectorQueryAlpha     = ", alpha: "
	keyFilterOperator    = ":=["
)
