// Package anthropic implements the Messages API of Anthropic, for Anthropic
// itself and for compatible providers.
//
// # Configuration
//
// [MessagesConfig] is the only source of settings; the environment is never
// read. An empty BaseURL selects Anthropic's endpoint, so a compatible provider
// must set its own. APIKey is the only credential, and Headers cannot add
// another.
//
// # Requests
//
// A request extension adds fields that Core does not have. A field that Core
// owns is an error. The Messages API has no frequency penalty or presence
// penalty, so setting one is an error. An output schema that the API cannot
// enforce as written, for example one with numeric bounds, an open object, or
// recursion, fails with [corechat.ErrUnsupportedOutputFormat].
//
// # Responses
//
// A JSON body and each event of a stream are limited to
// [httpguard.DefaultMaxJSONResponseBytes]. Events out of order, or a stream
// that ends before message_stop, fail with [corechat.ErrInvalidResponse]. A
// server tool other than the hosted tool search, and the stop reason
// pause_turn, fail with [errors.ErrUnsupported] after the deltas before them.
// Citations of documents refer to the documents of the request, including those
// in tool results.
package anthropic
