// Package rag adapts Scope retrieval capabilities to the official OpenTelemetry
// tracing and metrics APIs. The rag module does not import OpenTelemetry; this
// module decorates it from outside so a core-only consumer never inherits the
// telemetry dependency.
//
// Only the operation name and returned document count become attributes; query
// text and document content are never recorded. A panicking retriever ends the
// observation and re-panics the original value unchanged.
//
// Vector-store operation decorators expose only the Core operation they wrap.
// A RAG source or destination also needs provider admission before embedding.
// Compose the original store's admission methods with its decorated operations,
// as the vectorStoreComposition example shows; the store retains all validation.
package rag
