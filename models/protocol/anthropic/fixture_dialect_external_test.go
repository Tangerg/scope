package anthropic_test

import anthropicprotocol "github.com/Tangerg/scope/models/protocol/anthropic"

func testMessagesDialect() anthropicprotocol.Dialect {
	return anthropicprotocol.Dialect{Provider: "anthropic", Revision: anthropicprotocol.MessagesRevision20261021, APIKeyScheme: anthropicprotocol.APIKeySchemeBearer, NativeJSONSchema: true}
}
