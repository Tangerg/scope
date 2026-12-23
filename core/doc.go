// Package core is the module overview for the Scope narrow waist. It declares
// no API of its own.
//
// Core owns the serializable, provider-neutral protocols that every provider
// implements and every capability module consumes. It owns no provider SDK,
// network backend, tokenizer vocabulary, agent control flow, or telemetry.
// Schema derivation belongs to the jsonschema module and HTTP policy to
// httpguard below Core; retries, approvals, planning, and durable execution
// belong to Agent or the Host.
//
// # Modality protocols
//
// Each modality package owns one request and response protocol and a minimal
// [github.com/Tangerg/scope/core/chat.Model]-shaped interface that carries it.
// A Model has only Call; a provider that can stream implements the separate
// Streamer, whose iter.Seq2 ends on early stop, cancellation, or the first
// error. Every modality exports ErrInvalidOptions, ErrInvalidRequest, and
// ErrInvalidResponse; classify them with errors.Is, never by message text.
//
// Requests carry per-call overrides only: provider defaults and identity are
// fixed when an implementation is constructed, and provider-only options go in
// JSON-safe Options.Extensions rather than an arbitrary parameter bag.
// Construction admits defaults by the rules of a call, so a default no request
// could send fails there. It requires a default model only when the model
// selects the wire contract; otherwise a request may supply it.
//
// # Serialization
//
// Protocol values use [encoding/json/v2] for validation and serialization. The
// caller controls layout and escaping. Protocols own nested values, preserving
// exact numbers and required zeroes even under caller options and callbacks.
// They reject unknown JSON members and anything that cannot cross JSON
// losslessly, and never hold a closure, reader, logger, or client.
//
// An omitted options member and an empty options object both select defaults.
// A null options object is invalid. An explicit zero override such as a rerank
// TopK of zero retains its presence.
//
// [encoding/json/v2.UnmarshalDecode] consumes one value at a time. To replace
// state from a whole document, unmarshal into a fresh value and publish it only
// after [encoding/json/v2.Unmarshal] has also checked for trailing input.
package core
