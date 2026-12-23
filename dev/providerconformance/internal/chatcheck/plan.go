// Package chatcheck plans the chat tests of the official APIs and turns the
// events of go test into evidence.
package chatcheck

const (
	LiveSelectionEnv = "SCOPE_TEST_CHAT_LIVE"
	OutputEnv        = "SCOPE_TEST_CHAT_EVIDENCE_OUTPUT"
)

// Entry names an API and the tests that prove what its adapter supports. KeyEnv
// and ModelEnv are the variables that a live test needs.
type Entry struct {
	ID        string
	KeyEnv    string
	ModelEnv  string
	BaseURL   string
	Directory string
	Tests     []Case
}

type Case struct {
	Test      string  `json:"test"`
	Semantics string  `json:"semantics"`
	Support   Support `json:"support"`
}

type Support string

const (
	SupportUnknown     Support = "unknown"
	SupportSupported   Support = "supported"
	SupportUnsupported Support = "unsupported"
)

func Plan() []Entry {
	return []Entry{
		{
			ID: "openai-chat", KeyEnv: "SCOPE_TEST_OPENAI_KEY", ModelEnv: "SCOPE_TEST_OPENAI_CHAT_MODEL",
			BaseURL: "https://api.openai.com/v1", Directory: "models/protocol/openai",
			Tests: []Case{
				{Test: "TestCompatibleChat_CoreConformance", Semantics: "ordered_parts_tools_citations_usage", Support: SupportSupported},
				{Test: "TestChat_BehaviorConformance", Semantics: "cancellation_early_stop_first_error", Support: SupportSupported},
			},
		},
		{
			ID: "openai-responses", KeyEnv: "SCOPE_TEST_OPENAI_KEY", ModelEnv: "SCOPE_TEST_OPENAI_RESPONSES_MODEL",
			BaseURL: "https://api.openai.com/v1", Directory: "models/protocol/openai",
			Tests: []Case{
				{Test: "TestResponses_CoreConformance", Semantics: "ordered_parts_tools_citations_usage", Support: SupportSupported},
				{Test: "TestResponses_BehaviorConformance", Semantics: "cancellation_early_stop_first_error", Support: SupportSupported},
				{Test: "TestResponsesTerminalStatesMatchAcrossCallAndStream", Semantics: "terminal_states", Support: SupportSupported},
				{Test: "TestResponsesChatRejectsUnsupportedOptions", Semantics: "top_k", Support: SupportUnsupported},
			},
		},
		{
			ID: "anthropic-messages", KeyEnv: "SCOPE_TEST_ANTHROPIC_KEY", ModelEnv: "SCOPE_TEST_ANTHROPIC_MESSAGES_MODEL",
			BaseURL: "https://api.anthropic.com", Directory: "models/protocol/anthropic",
			Tests: []Case{
				{Test: "TestChat_CoreConformance", Semantics: "ordered_parts_tools_citations_usage", Support: SupportSupported},
				{Test: "TestChat_BehaviorConformance", Semantics: "cancellation_early_stop_first_error", Support: SupportSupported},
				{Test: "TestMessagesRequireCompleteTerminalSequence", Semantics: "terminal_states", Support: SupportSupported},
			},
		},
		{
			ID: "google-generate-content", KeyEnv: "SCOPE_TEST_GOOGLE_KEY", ModelEnv: "SCOPE_TEST_GOOGLE_CHAT_MODEL",
			BaseURL: "https://generativelanguage.googleapis.com", Directory: "models/google/internal/protocol",
			Tests: []Case{
				{Test: "TestChat_CoreConformance", Semantics: "ordered_parts_tools_reasoning_usage", Support: SupportSupported},
				{Test: "TestChat_BehaviorConformance", Semantics: "cancellation_early_stop_first_error", Support: SupportSupported},
				{Test: "TestProtocolToolChoiceUsesOneCoreSurface", Semantics: "single_tool_parallelism", Support: SupportUnsupported},
			},
		},
	}
}

type LiveScenario string

const (
	LiveText          LiveScenario = "text"
	LiveToolRoundTrip LiveScenario = "tool_round_trip"
	LiveJSONSchema    LiveScenario = "json_schema"
)

func LiveCases(entry string) []Case {
	var cases []Case
	for _, scenario := range [...]LiveScenario{LiveText, LiveToolRoundTrip, LiveJSONSchema} {
		cases = append(cases, Case{Test: "TestChatLive/" + entry + "/" + string(scenario), Semantics: string(scenario), Support: SupportSupported})
	}
	return cases
}
