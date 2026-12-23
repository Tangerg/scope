// Package core is the module overview for the Scope narrow waist. It declares no
// API of its own; every capability lives in a sibling package listed below.
//
// Core owns the serializable, provider-neutral protocols that every provider
// implements and every capability module consumes. It owns no provider SDK,
// network backend, tokenizer vocabulary, agent control flow, or telemetry.
//
// # Protocols
//
// Each modality package owns one request and response protocol and a minimal
// [github.com/Tangerg/scope/core/chat.Model]-shaped interface that carries it:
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
// A modality's Model has only Call; a provider that can stream implements the
// separate Streamer, whose iter.Seq2 ends on early stop, cancellation, or the
// first error. Every modality exports ErrInvalidOptions, ErrInvalidRequest, and
// ErrInvalidResponse; classify them with errors.Is, never by message text.
// Requests carry per-call overrides only: provider defaults and identity are
// fixed when an implementation is constructed, and provider-only options go in
// JSON-safe Options.Extensions rather than an arbitrary parameter bag.
// Construction admits defaults by the rules of a call, so a default no request
// could send fails there. It requires a default model only when the model
// selects the wire contract; otherwise a request may supply it. Protocol
// values use [encoding/json/v2] for validation and serialization. The caller
// controls layout and escaping. Protocols own nested values, preserving exact
// numbers and required zeroes even under caller options and callbacks.
// An omitted options member and an empty options object both select defaults.
// A null options object is invalid. An explicit zero override such as a
// rerank TopK of zero retains its presence.
// [encoding/json/v2.UnmarshalDecode] consumes one value at a time. To replace
// state from a whole document, unmarshal into a fresh value and publish it
// only after [encoding/json/v2.Unmarshal] has also checked for trailing input.
// Protocol values reject unknown JSON members and anything that cannot cross JSON
// losslessly, and never hold a closure, reader, logger, or client.
//
// # Shared values and capabilities
//
// content, document, media, metadata, timestamp, and vector own the values the
// protocols embed. tool, tokenizer, and vectorstore own the capabilities that
// span modalities: executable tools and their authorization boundary, token
// counting, and semantic storage and search. invocation owns the execution
// evidence of a complete model call.
//
// chatclient and embeddingclient add request admission, prompt templates, and
// structured output without changing the protocols, and decision/chatmodel lets
// a structured chat model answer Decision requests. chat.Wrap and tool.Wrap
// compose middleware. vectorstore/inmemory is an in-process reference store,
// and modeltest and vectorstore/storetest are the conformance suites every
// implementation runs.
//
// Core imports no sibling module, provider SDK, concrete tokenizer, or
// OpenTelemetry. Schema derivation belongs to the jsonschema module and HTTP
// policy to httpguard below Core; retries, approvals, planning, and durable
// execution belong to Agent or the Host.
package core
