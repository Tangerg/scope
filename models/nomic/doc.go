// Package nomic implements Core embedding against Nomic Atlas
// (nomic-embed-text v1 and v1.5). task_type, long_text_mode, and
// max_tokens_per_text use [EmbeddingRequestExtensionKey]; unknown controls are
// rejected so a misspelled truncation policy cannot vanish.
package nomic
