package cohere

import "fmt"

// EmbeddingInputType tells Cohere what the embedded texts are for. Vectors of
// different purposes are not interchangeable.
type EmbeddingInputType string

const (
	InputTypeSearchDocument EmbeddingInputType = "search_document"
	InputTypeSearchQuery    EmbeddingInputType = "search_query"
	InputTypeClassification EmbeddingInputType = "classification"
	InputTypeClustering     EmbeddingInputType = "clustering"
	InputTypeImage          EmbeddingInputType = "image"
)

func (e EmbeddingInputType) Validate() error {
	switch e {
	case InputTypeSearchDocument, InputTypeSearchQuery, InputTypeClassification, InputTypeClustering, InputTypeImage:
		return nil
	default:
		return fmt.Errorf("cohere: unsupported input_type %q", e)
	}
}

// EmbeddingTruncation selects which end of an over-long input Cohere discards.
type EmbeddingTruncation string

const (
	TruncateNone  EmbeddingTruncation = "NONE"
	TruncateStart EmbeddingTruncation = "START"
	TruncateEnd   EmbeddingTruncation = "END"
)

func (e EmbeddingTruncation) Validate() error {
	switch e {
	case TruncateNone, TruncateStart, TruncateEnd:
		return nil
	default:
		return fmt.Errorf("cohere: unsupported truncate %q", e)
	}
}

const maximumRequestPriority = 999

func validateRequestPriority(priority int) error {
	if priority < 0 || priority > maximumRequestPriority {
		return fmt.Errorf("cohere: priority must be between 0 and %d", maximumRequestPriority)
	}
	return nil
}
