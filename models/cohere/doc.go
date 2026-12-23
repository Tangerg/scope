// Package cohere implements embedding and reranking with the v2 API of Cohere.
//
// Cohere cuts a text that is too long without saying so. For an embedding,
// [TruncateNone] selects an error instead. A rerank always cuts, at
// MaxTokensPerDoc. Its scores are between 0 and 1.
//
// The usage counts input tokens. [BilledInputTokensMetadataKey] and
// [RerankSearchUnitsMetadataKey] hold what Cohere bills.
package cohere
