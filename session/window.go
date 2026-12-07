package session

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
)

var (
	ErrInvalidWindow  = errors.New("session: invalid message window")
	ErrWindowTooSmall = errors.New("session: message window too small")
)

var _ Reader = WindowReader{}

// WindowReader projects reads to at most limit messages: a suffix of complete
// conversation turns. A user message starts a turn; every following assistant
// and tool message remains in that turn until the next user message. This
// projection owns no write or clear authority. Read returns ErrWindowTooSmall
// rather than splitting the newest complete turn.
type WindowReader struct {
	reader Reader
	limit  int
}

func NewWindowReader(reader Reader, limit int) (WindowReader, error) {
	if lo.IsNil(reader) {
		return WindowReader{}, ErrNilReader
	}
	if limit <= 0 {
		return WindowReader{}, fmt.Errorf("%w: limit must be greater than zero", ErrInvalidWindow)
	}
	return WindowReader{reader: reader, limit: limit}, nil
}

func (w WindowReader) Read(ctx context.Context, conversationID ConversationID) ([]chat.Message, error) {
	messages, err := w.reader.Read(ctx, conversationID)
	if err != nil {
		return nil, err
	}
	if len(messages) <= w.limit {
		return messages, nil
	}

	cut := len(messages) - w.limit
	for i := cut; i < len(messages); i++ {
		if messages[i].Role == chat.RoleUser {
			if err := chat.ValidateContextReplacement(messages, messages[i:], true); err != nil {
				return nil, fmt.Errorf("%w: %w", ErrInvalidWindow, err)
			}
			// Release the discarded prefix of the reader's detached snapshot.
			return slices.Clone(messages[i:]), nil
		}
	}

	// The newest turn starts before the window. A leading assistant or tool
	// sequence is one turn when no user message precedes it.
	start := cut - 1
	for start > 0 && messages[start].Role != chat.RoleUser {
		start--
	}
	return nil, fmt.Errorf("%w: newest turn has %d messages, available limit is %d", ErrWindowTooSmall, len(messages)-start, w.limit)
}
