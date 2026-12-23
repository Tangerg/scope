package elicitation

// firstProtocolVersion is the first MCP revision with per-request form
// elicitation, including input requests carried by a tool result.
const firstProtocolVersion = "2026-07-28"

// MCP revisions are ISO dates, so later revisions sort after earlier ones.
func Supported(protocolVersion string) bool {
	return protocolVersion >= firstProtocolVersion
}

const FormMode = "form"

const ObjectSchemaType = "object"

const SchemaDialect = "https://json-schema.org/draft/2020-12/schema"

const (
	Accept  = "accept"
	Decline = "decline"
	Cancel  = "cancel"
)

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
