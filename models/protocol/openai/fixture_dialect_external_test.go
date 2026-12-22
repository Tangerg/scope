package openai_test

import wire "github.com/Tangerg/scope/models/protocol/openai"

func testChatDialect() wire.DialectConfig {
	return wire.DialectConfig{Provider: "openai", TokenLimitField: wire.TokenLimitMaxCompletionTokens, RequestStreamUsage: true}
}

func testResponsesDialect() wire.ResponsesDialect { return wire.ResponsesDialect{Provider: "openai"} }
