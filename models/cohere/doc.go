// Package cohere implements Core embedding and reranking with Cohere's v2 API.
//
// Embedding callers choose input_type explicitly through EmbeddingRequestOptions,
// because query, document, classification, and clustering embeddings differ.
// Only float vectors are represented, and a request above
// [MaxTextsPerEmbedRequest] texts is refused before it is sent. Cohere truncates
// over-long input from the end by default without reporting it; set truncate to
// NONE through the request extension to get an error instead.
//
// Rerank returns indices into the caller's document batch with Cohere's [0, 1]
// relevance scores unchanged. Cohere's 1,000-document guidance is advisory and
// not enforced. Documents longer than max_tokens_per_doc (default 4096) are
// silently truncated; [RerankRequestOptions] sets it.
//
// Core usage records input tokens only. Billed input tokens and billed search
// units remain under BilledInputTokensMetadataKey and
// RerankSearchUnitsMetadataKey, and missing counts stay absent.
package cohere
