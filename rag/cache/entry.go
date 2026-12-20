package cache

import (
	"errors"
	"iter"
	"slices"
	"time"

	"github.com/Tangerg/scope/core/chat"
)

// Entry is the immutable answer to a scoped query. A cached answer
// cannot carry provider receipts or opaque replay state.
type Entry struct {
	scope     string
	text      []string
	model     string
	expiresAt time.Time
}

// NewEntry imports an answer from storage. Check its plain-text projection
// against the same chat contract that admits a freshly generated response.
func NewEntry(scope string, expiresAt time.Time, model string, text ...string) (Entry, error) {
	if scope == "" || expiresAt.IsZero() {
		return Entry{}, errors.New("rag/cache: missing scope or expiry")
	}
	entry := Entry{scope: scope, text: text, model: model, expiresAt: expiresAt}
	if err := entry.response().Validate(); err != nil {
		return Entry{}, err
	}
	entry.text = slices.Clone(text)
	return entry, nil
}

func (e Entry) Scope() string          { return e.scope }
func (e Entry) Model() string          { return e.model }
func (e Entry) ExpiresAt() time.Time   { return e.expiresAt }
func (e Entry) Text() iter.Seq[string] { return slices.Values(e.text) }

func (e Entry) response() *chat.Response {
	message := chat.Message{Role: chat.RoleAssistant, Parts: make([]chat.Part, len(e.text))}
	for i, text := range e.text {
		message.Parts[i] = chat.NewTextPart(text)
	}
	return &chat.Response{
		Output:   &chat.Output{Message: &message, FinishReason: chat.FinishReasonStop},
		Metadata: &chat.ResponseMetadata{Model: e.model, Usage: &chat.Usage{}},
	}
}

// Generation has already validated the response. Retain only the text
// and model from a completed, invocation-independent answer.
func reusableEntry(scope string, response *chat.Response, expiresAt time.Time) (Entry, bool) {
	if response.Output.FinishReason != chat.FinishReasonStop || !plainText(response.Output.Message) {
		return Entry{}, false
	}
	parts := response.Output.Message.Parts
	entry := Entry{scope: scope, text: make([]string, len(parts)), expiresAt: expiresAt}
	for i := range parts {
		entry.text[i] = parts[i].Text
	}
	if response.Metadata != nil {
		entry.model = response.Metadata.Model
	}
	return entry, true
}
