// Package slog writes all three OpenTelemetry signals to a log/slog logger for
// local development, correlated by trace_id and span_id. Production builds
// replace these exporters with OTLP exporters without changing business code.
//
// Span and log attributes retain their OTel keys inside an attributes group,
// keeping them distinct from the SDK metadata and slog record fields. JSON
// consumers read an application attribute at attributes[key]; TextHandler
// renders it as attributes.key.
// Attribute arrays, maps, bytes, empty values, and nonfinite numbers follow
// the SDK's non-OTLP representation without flattening structured values.
//
// Callers that also import the standard library log/slog must alias one of
// the two packages.
package slog
