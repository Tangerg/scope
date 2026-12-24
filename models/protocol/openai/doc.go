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
// the model owns is an error. The Responses API has no frequency penalty,
// presence penalty, top-k, or stop sequences, so setting one is an error. A
// JSON Schema goes out as written, in strict mode, and the provider decides
// which keywords it accepts.
//
// The extension of a transcription or a translation becomes a multipart form,
// in which an element of the array a is the field a[] and the member b of the
// object a is the field a[b]. A name with brackets is an error; write the array
// or the object.
//
// # Responses
//
// A JSON body and each event of a stream are limited to
// [httpguard.DefaultMaxJSONResponseBytes]. A stream that ends before its last
// event fails with [corechat.ErrInvalidResponse]. Usage that the provider does
// not report stays unknown. Reasoning goes back only to the provider that
// issued it.
package openai
