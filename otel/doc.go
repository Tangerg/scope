// Package otel is the module overview for Scope's OpenTelemetry integration. It
// declares no API of its own; every adapter lives in a subpackage listed below.
//
// The module decorates Core capabilities from the outside through the official
// OpenTelemetry API; Core never imports OpenTelemetry.
//
//   - chat: chat calls and lazy streams.
//   - decision, embedding, image, moderation, rerank, speech, transcription: one
//     modality each.
//   - eval: an Assessment, with identity bound before its Evaluator runs.
//   - rag: retrieval.
//   - tool: tool invocation.
//   - session: conversation stores, in a dedicated module.
//   - vectorstore: the vector-store capabilities.
//   - agent: managed Process activation, Step, and Effect spans projected from
//     the committed log, plus Middleware for the run.Store and every dispatch.
//   - slog: development exporters that write all three signals to log/slog.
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
