package chat

type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type Output struct {
	Message      *Message `json:"message"`
	FinishReason string   `json:"finish_reason"`
}
