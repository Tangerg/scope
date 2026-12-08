// Package core is the module overview for the Scope narrow waist. It declares
// no API of its own; every capability lives in a sibling package listed below.
//
// Core owns the serializable, provider-neutral protocols that every provider
// implements and every capability module consumes: the protocol values, the
// minimal calling SPI of each modality, and the pure composition around them.
// It owns no provider SDK, no network backend, no tokenizer vocabulary, no
// agent control flow, and no telemetry.
//
// # Protocol packages
//
// Each modality package owns one request/response protocol and the minimal
// [github.com/Tangerg/scope/core/chat.Model]-shaped SPI that carries it:
//
//   - chat: messages, parts, tool calls, usage, and output format.
//   - decision: named predicates, choices, and rubric scores.
//   - embedding: text-to-vector requests and responses.
//   - image: image generation.
//   - moderation: content classification.
//   - rerank: query-to-document relevance ranking.
//   - speech: text-to-speech, with an independent Streamer.
//   - transcription: audio-to-text.
//
// Every one of them exports the same three sentinels — ErrInvalidOptions,
// ErrInvalidRequest, and ErrInvalidResponse — so providers and integrations
// classify failures identically. Chat extends that triple with its own protocol
// errors because its wire additionally models tool calls, parts, and usage.
// Classify protocol errors with errors.Is; never match on message text. Chat's
// invocation.Failure owns execution evidence for one complete model invocation. Its
// ClassifyFailure function preserves that scope across composed calls while
// errors.Is and errors.As retain the underlying diagnostics.
// JSON decoders reject unknown struct members before replacing the receiver,
// including nested protocol values. Metadata, namespaced extensions, JSON
// schemas, and tool-defined payloads retain their open data contracts.
// Protocol validation rejects strings and timestamps that cannot be encoded
// losslessly, so accepted values can cross the JSON boundary without repair.
//
// # Shared values
//
// The content, document, media, and metadata packages own the values the protocols embed:
// ordered text/media blocks and citations, the canonical Document, the Media container shared by every modality, and the
// JSON-safe typed extension values. The timestamp package owns lossless JSON
// admission for time.Time without introducing a competing time representation.
// The vector package owns numeric coordinate admission and precision conversion
// shared by embedding responses and precomputed-vector stores.
// A protocol DTO never carries a closure,
// reader, logger, tracer, registry, or native client.
//
// # Cross-protocol capabilities
//
// The tool, tokenizer, and vectorstore packages own the capabilities
// that are not specific to one modality: the executable tool contract with its
// binding and authorization boundary, token counting and encoding,
// and semantic indexing and search. The separate session module manages
// conversation context. Schema derivation and
// validation belong to the jsonschema foundation module below Core, which tool
// signatures and structured output build on.
//
// # Direct clients
//
// The chatclient and embeddingclient packages add the ordinary-path
// conveniences — request admission, prompt templates, and structured output —
// without changing the SPI. chat.Wrap and tool.Wrap are the ways to compose
// model and tool middleware; the agent module overview maps how they combine
// with the durable execution seams.
// The decision/chatmodel adapter lets a structured chat model answer Decision
// requests and marks its results as generated estimates.
// Option defaults stay with the provider that owns them. Core owns no transport:
// adapters bind their borrowed HTTP clients through the httpguard foundation
// module, and fail-closed screening is the separate safeguard module.
//
// # Streaming
//
// A modality's Model has only Call. Real streaming is a separate Streamer, so a
// provider that cannot stream never has to pretend it can. Streams are
// iter.Seq2 values; early caller stop, context cancellation, and first-error
// termination are all part of the contract.
//
// # Reference implementations and contract suites
//
// The vectorstore/inmemory package is an in-process reference store.
// The modeltest and vectorstore/storetest
// packages hold the reusable conformance suites an implementor runs to be held
// to the same protocol as every other provider. They contain no provider
// implementation and are never a dependency of production code.
//
// # Boundaries
//
// Core never imports a sibling module, a provider SDK, a concrete tokenizer
// vocabulary, or OpenTelemetry. Instrumentation lives in the otel module and
// decorates Core from the outside. Retries, approvals, planning, and durable
// execution are Agent or Host concerns.
package core
