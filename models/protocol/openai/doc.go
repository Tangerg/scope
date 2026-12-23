// Package openai implements the wire protocols of OpenAI, for OpenAI itself and
// for compatible providers.
//
// # Configuration
//
// A Config is the only source of settings; the environment is never read. An
// empty BaseURL selects OpenAI's endpoint, so a compatible provider must set
// its own. BaseURL must use HTTPS unless it names a loopback address. APIKey is
// the only credential, and Headers cannot add another.
//
// # Requests
//
// A request extension adds fields that Core does not have. A field that Core or
// the model owns is an error. A JSON Schema that strict mode cannot express
// exactly fails with [corechat.ErrUnsupportedOutputFormat]. The Responses API
// has no frequency penalty, presence penalty, top-k, or stop sequences, so
// setting one is an error.
//
// # Responses
//
// A JSON body and each event of a stream are limited to
// [httpguard.DefaultMaxJSONResponseBytes]. A stream that ends before its last
// event fails with [corechat.ErrInvalidResponse]. Usage that the provider does
// not report stays unknown. Reasoning goes back only to the provider that
// issued it.
package openai
