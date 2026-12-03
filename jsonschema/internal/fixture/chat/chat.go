// Package chat declares an Output whose name collides with package speech, so
// tests can prove that derived definitions keep their package identity.
package chat

type Message struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type Output struct {
	Message      *Message `json:"message"`
	FinishReason string   `json:"finish_reason"`
}
