package chat_test

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/chat"
)

func TestToolExchangesPairByProposalIDAndName(t *testing.T) {
	a := chat.ToolCall{ID: "a", Name: "read"}
	b := chat.ToolCall{ID: "b", Name: "search"}
	issue := chat.NewAssistantMessage(chat.NewToolCallPart(a), chat.NewToolCallPart(b))
	answer := chat.ToolResult{ID: a.ID, Name: a.Name}
	ra := chat.NewToolMessage(answer)
	rb := chat.NewToolMessage(chat.ToolResult{ID: b.ID, Name: b.Name})
	wrong := chat.NewToolMessage(chat.ToolResult{ID: a.ID, Name: b.Name})
	user := chat.NewUserMessage(chat.NewTextPart("next"))
	for _, messages := range [][]chat.Message{
		nil, {user}, {issue, rb, ra, issue, ra, rb},
	} {
		if err := chat.ValidateTranscript(messages); err != nil {
			t.Errorf("complete transcript: %v", err)
		}
	}
	for _, messages := range [][]chat.Message{
		{issue}, {ra}, {issue, ra, ra}, {issue, ra, issue, rb}, {issue, ra, user, rb}, {issue, wrong, rb},
		{chat.NewAssistantMessage(chat.NewToolCallPart(a), chat.NewToolCallPart(a)), ra},
		{issue, chat.NewToolMessage(answer, answer), rb},
	} {
		if err := chat.ValidateTranscript(messages); !errors.Is(err, chat.ErrContextReplay) {
			t.Errorf("invalid transcript %+v: %v", messages, err)
		}
	}
}

func TestTranscriptValidatesMessageShapeBeforeMatching(t *testing.T) {
	for _, message := range []chat.Message{
		chat.NewAssistantMessage(chat.Part{Kind: chat.PartToolCall}),
		chat.NewUserMessage(chat.NewToolCallPart(chat.ToolCall{ID: "a", Name: "read"})),
		chat.NewToolMessage(chat.ToolResult{ID: "a"}),
		chat.NewAssistantMessage(chat.NewTextPart("")),
	} {
		if err := chat.ValidateTranscript([]chat.Message{message}); !errors.Is(err, chat.ErrInvalidMessage) {
			t.Errorf("invalid message %+v: %v", message, err)
		}
	}
}
