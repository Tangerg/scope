package chat

// ToolLoading states whether a model receives a tool definition at once or must
// search for it.
type ToolLoading uint8

const (
	ToolLoadingEager ToolLoading = iota
	ToolLoadingDeferred
)

func (t ToolLoading) Valid() bool {
	return t == ToolLoadingEager || t == ToolLoadingDeferred
}
