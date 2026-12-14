// Package jina implements Core embedding and reranking against Jina AI's native
// APIs, covering the dense float output of the v5, v4, v3, CLIP, and code
// embedding models.
//
// Task type, late chunking, embedding_type, and normalization use
// [EmbeddingRequestExtensionKey]. An explicit task must belong to the effective
// model's schema; unknown controls and encodings other than float are rejected
// before provider I/O. Rerank returns indices into the caller's document batch
// and passes relevance scores, including negative ones, to [rerank.Score]
// unchanged: Jina declares no range, only that higher is more relevant.
package jina
