package typesense

const (
	fieldID        = "id"
	fieldContent   = "content"
	fieldMetadata  = "metadata"
	fieldEmbedding = "embedding"

	// A search returns whole documents without their vectors; a scan needs only
	// what its predicate reads and what ranking selects by.
	returnedFields   = fieldID + "," + fieldContent + "," + fieldMetadata
	membershipFields = fieldID + "," + fieldMetadata

	fieldTypeString     = "string"
	fieldTypeFloatArray = "float[]"
	distanceCosine      = "cosine"

	wildcardQuery = "*"
	mediaTypeJSON = "application/json"
	// importMediaType labels the JSONL import body as the Typesense client does.
	importMediaType = "application/octet-stream"

	vectorQueryStart     = ":(["
	vectorQueryNeighbors = "], k: "
	vectorQueryAlpha     = ", alpha: "
	keyFilterOperator    = ":=["
)
