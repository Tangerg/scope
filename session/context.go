package session

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
)

var (
	ErrContextConflict  = errors.New("session: context changed before compaction committed")
	ErrInvalidRange     = errors.New("session: invalid history range")
	ErrUnsafeCompaction = errors.New("session: compaction cannot preserve context integrity")
)

const MaxPageMessages = 256

// Cursor counts messages in a conversation's immutable history prefix.
type Cursor uint64

type Range struct {
	After Cursor
	Limit int
}

func (r Range) Validate() error {
	if r.Limit <= 0 || r.Limit > MaxPageMessages {
		return fmt.Errorf("%w: limit must be between 1 and %d", ErrInvalidRange, MaxPageMessages)
	}
	return nil
}

type Page struct {
	Messages []chat.Message
	Next     Cursor
	Head     Cursor
}

// RangeReader reads one bounded page of original history, including messages
// covered by compaction. Head cannot regress while the conversation is open.
// A page advances Next whenever the requested cursor precedes Head.
type RangeReader interface {
	ReadRange(context.Context, ConversationID, Range) (Page, error)
}

// ViewRevision identifies the exact source and compaction boundary a
// summarizer observed. Both coordinates participate in compare-and-set.
type ViewRevision struct {
	Head    Cursor
	Covered Cursor
}

// ContextView holds an optional summary and original messages after its
// coverage boundary. The raw history owns the original messages.
type ContextView struct {
	Revision ViewRevision
	Summary  string
	Messages []chat.Message
}

// ValidateBoundary checks a stored summary and the start of its retained
// history. Only raw ranges may begin inside a tool exchange.
func (c ContextView) ValidateBoundary() error {
	if c.Revision.Covered == 0 {
		if c.Summary != "" {
			return fmt.Errorf("%w: summary without covered history", ErrUnsafeCompaction)
		}
		return nil
	}
	if err := validateSummary(c.Summary); err != nil {
		return err
	}
	return validateTurnStart(c.Messages, 0)
}

func (c ContextView) Prompt() []chat.Message {
	if c.Summary == "" {
		return historyMessages(c.Messages).clone()
	}
	messages := make([]chat.Message, 1, len(c.Messages)+1)
	messages[0] = chat.NewAssistantMessage(chat.NewTextPart("Summary of earlier conversation:\n" + c.Summary))
	for _, message := range c.Messages {
		messages = append(messages, message.Clone())
	}
	return messages
}

const maxSummaryBytes = 64 << 10

// Compaction replaces an active prefix through Covered with a derived summary.
// The source boundary and its comparison coordinates address original history.
type Compaction struct {
	Expected ViewRevision
	Covered  Cursor
	Summary  string
}

func (c Compaction) ValidateFor(view ContextView) error {
	if c.Expected != view.Revision {
		return ErrContextConflict
	}
	if err := validateSummary(c.Summary); err != nil {
		return err
	}
	return validateCompactionPrefix(view, c.Covered)
}

func validateSummary(summary string) error {
	if len(summary) > maxSummaryBytes || strings.TrimSpace(summary) == "" || !utf8.ValidString(summary) {
		return fmt.Errorf("%w: invalid compaction summary", ErrUnsafeCompaction)
	}
	return nil
}

func validateTurnStart(messages []chat.Message, index Cursor) error {
	if index >= Cursor(len(messages)) || messages[index].Role != chat.RoleUser {
		return fmt.Errorf("%w: the boundary must preserve the start of a user turn", ErrUnsafeCompaction)
	}
	return nil
}

func validateCompactionPrefix(view ContextView, covered Cursor) error {
	if covered <= view.Revision.Covered || covered >= view.Revision.Head {
		return fmt.Errorf("%w: invalid compaction extent", ErrUnsafeCompaction)
	}
	count := covered - view.Revision.Covered
	if err := validateTurnStart(view.Messages, count); err != nil {
		return err
	}
	if err := chat.ValidateContextReplacement(view.Messages, view.Messages[count:], true); err != nil {
		return fmt.Errorf("%w: %w", ErrUnsafeCompaction, err)
	}
	return nil
}

type ContextStore interface {
	View(context.Context, ConversationID) (ContextView, error)
	// Compact compares and commits a boundary atomically with respect to
	// subsequent append, clear and compaction operations.
	Compact(context.Context, ConversationID, Compaction) error
}

type ActiveReader struct{ store ContextStore }

// NewActiveReader projects the active context through the direct middleware's
// Reader contract. RangeReader still exposes the immutable original messages.
func NewActiveReader(store ContextStore) (ActiveReader, error) {
	if lo.IsNil(store) {
		return ActiveReader{}, ErrNilReader
	}
	return ActiveReader{store: store}, nil
}

func (a ActiveReader) Read(ctx context.Context, id ConversationID) ([]chat.Message, error) {
	if a.store == nil {
		return nil, ErrNilReader
	}
	view, err := a.store.View(ctx, id)
	if errors.Is(err, ErrConversationClosed) {
		return []chat.Message{}, nil
	}
	if err != nil {
		return nil, err
	}
	return view.Prompt(), nil
}
