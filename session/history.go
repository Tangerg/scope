package session

import (
	"fmt"
	"slices"

	"github.com/Tangerg/scope/core/chat"
)

// A tool-calling assistant leaves the turn open. The caller supplies its tool
// exchange until a final assistant closes the turn and the store owns it.
func completesTurn(message *chat.Message) bool {
	return message != nil && message.Role == chat.RoleAssistant && !message.HasToolCalls()
}

type historyMessages []chat.Message

func (h historyMessages) clone() historyMessages {
	messages := make(historyMessages, len(h))
	for i := range h {
		messages[i] = h[i].Clone()
	}
	return messages
}

func (h historyMessages) validate() error {
	if err := chat.ValidateTranscript(h); err != nil {
		return fmt.Errorf("%w: history: %w", chat.ErrInvalidRequest, err)
	}
	return h.rejectSystemMessages()
}

func (h historyMessages) rejectSystemMessages() error {
	for index := range h {
		if h[index].Role == chat.RoleSystem {
			return fmt.Errorf("messages[%d]: %w", index, ErrSystemMessage)
		}
	}
	return nil
}

// The message codecs check each value on the way in and out. Only the
// relationship between messages and the storage policy belong here.
func (h historyMessages) validateBatch() error {
	if len(h) == 0 {
		return fmt.Errorf("%w: messages must not be empty", ErrInvalidBatch)
	}
	if err := h.rejectSystemMessages(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidBatch, err)
	}
	if err := chat.ValidateToolExchanges(h); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidBatch, err)
	}
	return nil
}

func (h historyMessages) openTurn() (systems, fresh historyMessages, err error) {
	start := slices.IndexFunc(h, func(message chat.Message) bool { return message.Role != chat.RoleSystem })
	if start < 0 || h[start].Role != chat.RoleUser {
		return nil, nil, fmt.Errorf("%w: history requires one current user-led turn after the system prefix", chat.ErrInvalidRequest)
	}
	for i := start + 1; i < len(h); i++ {
		if h[i].Role == chat.RoleUser || completesTurn(&h[i]) {
			return nil, nil, fmt.Errorf("%w: history owns prior turns; messages[%d] is outside the current open turn", chat.ErrInvalidRequest, i)
		}
	}
	if err := chat.ValidateToolExchanges(h[start:]); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", chat.ErrInvalidRequest, err)
	}
	return h[:start], h[start:], nil
}
