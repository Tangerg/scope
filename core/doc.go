// Package core documents the rules that the protocol packages below it share.
//
// # Models
//
// A modality package, such as [github.com/Tangerg/scope/core/chat], defines a
// request, a response, and the Model that exchanges them. Every Model keeps
// these rules:
//
//   - It rejects an invalid request, or an option it cannot express, before any
//     provider I/O.
//   - It neither retains nor changes the request, and the response belongs to
//     the caller.
//   - errors.Is still finds a canceled or expired context in its error, and
//     [github.com/Tangerg/scope/core/invocation.ClassifyFailure] states what
//     the error proves about the call.
//   - Its defaults are fixed at construction, which rejects a default that no
//     request could send. A default model is required only where the model
//     selects the wire format.
//
// A provider that streams also implements the package's Streamer. The sequence
// starts provider work when it is iterated, yields at most one error, as its
// last item, and has released the provider's resources when a loop breaks off.
//
// Every modality package classifies its errors as ErrInvalidOptions,
// ErrInvalidRequest, or ErrInvalidResponse.
//
// # Serialization
//
// Protocol values encode and decode through [encoding/json/v2]. Whatever
// options the caller passes, decoding rejects unknown members and keeps numbers
// exact, and encoding keeps a zero that carries meaning, such as a rerank TopK
// of zero. An omitted options member and an empty options object both select
// the defaults; null is invalid.
//
// [encoding/json/v2.Unmarshal] reports trailing input only after it has changed
// its target, so decode a whole document into a fresh value before replacing
// existing state.
package core
