// Package otel is the module overview for Scope's OpenTelemetry integration. It
// declares no API of its own.
//
// The module decorates Scope capabilities from the outside through the official
// OpenTelemetry API; Core never imports OpenTelemetry.
//
// Streaming chat and speech record time to first chunk and time per chunk at
// arrival; chat counts metadata-only deltas, so first chunk is not first token.
// Token metrics keep known usage when generation fails, and cache and reasoning
// counts are subsets of the totals. Finish reasons and response models are
// recorded only when observed.
//
// Prompts, queries, documents, media, transcripts, and evaluation subjects never
// enter telemetry. error.type is a metric dimension, so errortelemetry records a
// stable, content-free classification: context.canceled and
// context.deadline_exceeded for cancellation, the capability's error name for
// malformed requests and responses, otherwise semconv.ErrorType, and panic for a
// panic, which is re-raised unchanged. Model decorators can also emit
// gen_ai.client.operation.exception events through an optional LoggerProvider.
package otel
