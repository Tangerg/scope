// Package elicitation names the MCP form-elicitation vocabulary that the pinned
// SDK leaves as bare strings. The remote-tool client and the managed server
// speak the same protocol, so they share one declaration of it.
package elicitation

// firstProtocolVersion is the first MCP revision with per-request form
// elicitation, including input requests carried by a tool result.
const firstProtocolVersion = "2026-07-28"

// Supported reports whether a negotiated revision carries per-request form
// elicitation. MCP revisions are ISO dates, so later revisions sort after it.
func Supported(protocolVersion string) bool {
	return protocolVersion >= firstProtocolVersion
}

const FormMode = "form"

const ObjectSchemaType = "object"

// SchemaDialect is the JSON Schema dialect used for MCP forms.
const SchemaDialect = "https://json-schema.org/draft/2020-12/schema"

// Only Accept carries content.
const (
	Accept  = "accept"
	Decline = "decline"
	Cancel  = "cancel"
)

// ValidResponse treats an empty submitted object as present.
func ValidResponse(action string, hasContent bool) bool {
	switch action {
	case Accept:
		return hasContent
	case Decline, Cancel:
		return !hasContent
	default:
		return false
	}
}
