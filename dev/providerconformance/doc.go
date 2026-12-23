// Package providerconformance checks what must be the same for all providers.
//
// TestChatEvidence records which chat capabilities the official APIs support:
//
//	SCOPE_TEST_CHAT_EVIDENCE_OUTPUT=/tmp/scope-chat-evidence.json go test -count=1 -timeout=13m -run '^TestChatEvidence$' -v .
//
// It uses local servers, unless SCOPE_TEST_CHAT_LIVE names entries of the plan
// in internal/chatcheck, separated by commas. Such an entry calls the live API,
// at a cost, and needs its key and its model in the variables that the plan
// names. The output contains the revision of the source, but no credentials and
// no output of a test.
package providerconformance
