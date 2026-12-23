// Package slog writes OpenTelemetry traces, metrics, and logs to a
// [log/slog.Logger] for local development. Production code uses OTLP exporters
// instead.
//
// The records of a trace have the keys trace_id and span_id. The attributes of
// a span or a log record form a group named attributes and keep their keys.
// Arrays and maps are written as JSON, and bytes, NaN, and infinities as text.
//
// slog does not report the failure of a handler, so these exporters do not
// either.
package slog
