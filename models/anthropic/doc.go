// Package anthropic binds the official Anthropic endpoints: [NewMessages] for the
// native Messages API, [NewChatCompletions] for the OpenAI-compatible endpoint,
// and a Messages text counter for isolated token estimation. The wire protocols
// belong to [github.com/Tangerg/scope/models/protocol/anthropic] and
// [github.com/Tangerg/scope/models/protocol/openai]; this package owns the
// binding's identity, endpoints, and limits.
//
// [NewMessages] implements the 2026-10-21 Messages contract with bearer
// authentication and rejects temperature, top_p, and top_k before sending a
// request. Anthropic presents the OpenAI-compatible endpoint as a testing aid
// that ignores reasoning_effort, presence_penalty, frequency_penalty, and
// response_format and caps temperature at 1, so [NewChatCompletions] refuses
// those options and JSON output formats rather than letting them vanish.
package anthropic
