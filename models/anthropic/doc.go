// Package anthropic calls the APIs of Anthropic.
//
// [NewMessages] uses the revision 2026-10-21 of the Messages API, which has no
// temperature, top_p, or top_k, so setting one is an error.
//
// [NewChatCompletions] uses the OpenAI-compatible API, which Anthropic offers
// for tests. That API ignores a reasoning effort, a presence penalty, and a
// frequency penalty, and lowers a temperature above 1, so these are errors. A
// JSON Schema is its only JSON output format.
package anthropic
