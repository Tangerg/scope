package openai_test

import openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"

func testChatDialect() openaiprotocol.DialectConfig {
	return openaiprotocol.DialectConfig{Provider: "openai", TokenLimitField: openaiprotocol.TokenLimitMaxCompletionTokens, RequestStreamUsage: true}
}

func testResponsesDialect() openaiprotocol.ResponsesDialect {
	return openaiprotocol.ResponsesDialect{Provider: "openai"}
}
