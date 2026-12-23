package a2a

const (
	// WaitMetadataKey names the external wait a question opens. The value is a
	// string only the agent interprets; the answering message repeats it.
	WaitMetadataKey = "scope.wait"
	// AnswerSchemaMetadataKey carries the JSON Schema an answer must satisfy,
	// as exact text that survives SDK metadata conversion.
	AnswerSchemaMetadataKey = "scope.answer_schema"
	// ExternalWaitExtension is the A2A extension URI agents declare to
	// publish external waits through this metadata.
	ExternalWaitExtension = "urn:scope:a2a:external-wait"
)
