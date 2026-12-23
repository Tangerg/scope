package a2a

const (
	// WaitMetadataKey names, in the metadata of a question, the external wait
	// that it opens. The value is a string that only the agent interprets, and
	// that the answer repeats.
	WaitMetadataKey = "scope.wait"
	// AnswerSchemaMetadataKey holds, in the metadata of a question, the JSON
	// Schema of the answer, encoded as a string.
	AnswerSchemaMetadataKey = "scope.answer_schema"
	// ExternalWaitExtension is the URI of the A2A extension that an agent
	// declares if its questions use these keys.
	ExternalWaitExtension = "urn:scope:a2a:external-wait"
)
