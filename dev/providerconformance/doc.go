// Package providerconformance checks the cross-provider consistency that no
// single provider module can check, since providers never import each other:
// that every provider constructs the same way, exposes the same shape, and
// classifies failures with the same vocabulary. Product modules never depend on
// it. A provider that fails a check is fixed, not the check relaxed.
//
// TestChatEvidence records which chat capabilities four official bindings
// support (OpenAI Chat Completions and Responses, Anthropic Messages, and Google
// GenerateContent). Offline evidence uses local SDK transports and proves
// adapter semantics, not live model behavior. From this directory:
//
//	SCOPE_TEST_CHAT_EVIDENCE_OUTPUT=/tmp/scope-chat-evidence.json go test -count=1 -timeout=13m -run '^TestChatEvidence$' -v .
//
// SCOPE_TEST_CHAT_LIVE selects live bindings by name, such as
// openai-chat,openai-responses. Each needs its key and model variables, with no
// defaults or fallbacks:
//
//   - openai-chat: SCOPE_TEST_OPENAI_KEY, SCOPE_TEST_OPENAI_CHAT_MODEL
//   - openai-responses: SCOPE_TEST_OPENAI_KEY, SCOPE_TEST_OPENAI_RESPONSES_MODEL
//   - anthropic-messages: SCOPE_TEST_ANTHROPIC_KEY, SCOPE_TEST_ANTHROPIC_MESSAGES_MODEL
//   - google-generate-content: SCOPE_TEST_GOOGLE_KEY, SCOPE_TEST_GOOGLE_CHAT_MODEL
//
// Live runs use only the official HTTPS origins, at most eight requests and 256
// output tokens per generation for each binding, and a 12-minute deadline;
// provider pricing still applies. A capability counts as supported or
// unsupported only after its test passes, and a provider error never counts as
// unsupported. The report records the source revision and excludes credentials
// and test output; run from a clean checkout to tie it to one revision.
package providerconformance
