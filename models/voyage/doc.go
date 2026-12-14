// Package voyage implements Core embedding and reranking against Voyage AI's
// native API, including output_dimension truncation for the voyage-4 family.
//
// Requests above [MaxTextsPerEmbedRequest] texts or
// [MaxDocumentsPerRerankRequest] documents are refused before they are sent;
// per-model token caps surface as provider errors. Voyage truncates over-long
// embedding and rerank input by default without reporting it; set truncation to
// false through the request extension to get an error instead.
//
// Voyage states no range for relevance_score, so each finite score reaches
// [rerank.Score] unchanged; higher means more relevant to that query only.
package voyage
