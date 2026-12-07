package chat

// ToolLoading controls how a tool definition is offered for one interaction.
// The zero value offers the definition eagerly.
type ToolLoading uint8

const (
	ToolLoadingEager ToolLoading = iota
	ToolLoadingDeferred
)

func (t ToolLoading) Valid() bool {
	return t == ToolLoadingEager || t == ToolLoadingDeferred
}
