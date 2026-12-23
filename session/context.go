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

// Cursor counts messages from the start of a conversation's history.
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

// End returns the cursor after the last message that a page can hold if the
// history ends at head.
func (r Range) End(head Cursor) (Cursor, error) {
	if err := r.Validate(); err != nil {
		return 0, err
	}
	if r.After > head {
		return 0, ErrInvalidRange
	}
	return r.After + min(Cursor(r.Limit), head-r.After), nil
}

type Page struct {
	Messages []chat.Message
	Head     Cursor
}

// Next returns the cursor after p, the page that a reader returned for query.
// It returns [ErrInvalidRange] if p holds more messages than query allows, or
// none while some remain.
func (p Page) Next(query Range) (Cursor, error) {
	end, err := query.End(p.Head)
	if err != nil {
		return 0, err
	}
	count := Cursor(len(p.Messages))
	if count > end-query.After || count == 0 && query.After < end {
		return 0, ErrInvalidRange
	}
	return query.After + count, nil
}

// RangeReader reads the original history of a conversation in pages, including
// the messages that a summary covers. A page can start or end inside a tool
// exchange, and it holds at least one message if After precedes Head. Head
// never decreases while the conversation is open.
type RangeReader interface {
	ReadRange(context.Context, ConversationID, Range) (Page, error)
}

// ViewRevision identifies the state of a [ContextView] that a summary was made
// from.
type ViewRevision struct {
	Head    Cursor
	Covered Cursor
}

const maxSummaryBytes = 64 << 10

// Summary replaces the first Covered messages of a conversation with a text.
// The zero value covers none.
type Summary struct {
	covered Cursor
	text    string
}

func NewSummary(covered Cursor, text string) (Summary, error) {
	if covered == 0 && text == "" {
		return Summary{}, nil
	}
	if covered == 0 || len(text) > maxSummaryBytes || strings.TrimSpace(text) == "" || !utf8.ValidString(text) {
		return Summary{}, fmt.Errorf("%w: invalid compaction summary", ErrUnsafeCompaction)
	}
	return Summary{covered: covered, text: text}, nil
}

func (s Summary) Covered() Cursor { return s.covered }
func (s Summary) Text() string    { return s.text }

// ContextView holds a summary and all messages that follow it.
type ContextView struct {
	Summary  Summary
	Messages []chat.Message
}

func (c ContextView) Revision() ViewRevision {
	return ViewRevision{Head: c.Summary.covered + Cursor(len(c.Messages)), Covered: c.Summary.covered}
}

// ValidateBoundary returns [ErrUnsafeCompaction] if there is a summary and the
// messages after it do not start with a user message.
func (c ContextView) ValidateBoundary() error {
	if c.Summary.covered == 0 {
		return nil
	}
	if c.Revision().Head < c.Summary.covered {
		return ErrInvalidRange
	}
	return validateTurnStart(c.Messages, 0)
}

// Prompt returns the messages for a model, with the summary as an assistant
// message before the others. They share storage with c.
func (c ContextView) Prompt() []chat.Message {
	if c.Summary.covered == 0 {
		if len(c.Messages) == 0 {
			return []chat.Message{}
		}
		return c.Messages
	}
	prefix := chat.NewAssistantMessage(chat.NewTextPart("Summary of earlier conversation:\n" + c.Summary.text))
	messages := make([]chat.Message, 1, len(c.Messages)+1)
	messages[0] = prefix
	return append(messages, c.Messages...)
}

// ValidateCompaction checks that next can replace the messages before it in c.
// It returns [ErrContextConflict] if expected is not the revision of c. A
// [ContextStore] calls it in the transaction that stores next.
func (c ContextView) ValidateCompaction(expected ViewRevision, next Summary) error {
	if expected != c.Revision() {
		return ErrContextConflict
	}
	return c.validatePrefix(next.covered)
}

func validateTurnStart(messages []chat.Message, index Cursor) error {
	if index >= Cursor(len(messages)) || messages[index].Role != chat.RoleUser {
		return fmt.Errorf("%w: the boundary must preserve the start of a user turn", ErrUnsafeCompaction)
	}
	return nil
}

func (c ContextView) validatePrefix(covered Cursor) error {
	if covered <= c.Summary.covered {
		return fmt.Errorf("%w: invalid compaction extent", ErrUnsafeCompaction)
	}
	count := covered - c.Summary.covered
	if err := validateTurnStart(c.Messages, count); err != nil {
		return err
	}
	if err := chat.ValidateContextReplacement(c.Messages, c.Messages[count:], true); err != nil {
		return fmt.Errorf("%w: %w", ErrUnsafeCompaction, err)
	}
	return nil
}

type ContextStore interface {
	// View returns a view that the caller owns. It is empty for an unknown
	// conversation, and a closed one returns [ErrConversationClosed].
	View(context.Context, ConversationID) (ContextView, error)
	// Compact stores a summary if the conversation still has the given
	// revision, and returns [ErrContextConflict] otherwise. The check and the
	// write are atomic with respect to appends, turns, Clear, and other
	// compactions.
	Compact(context.Context, ConversationID, ViewRevision, Summary) error
}

type ActiveReader struct{ store ContextStore }

// NewActiveReader returns a [Reader] that reads [ContextView.Prompt] instead of
// the whole history.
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
	if err := view.ValidateBoundary(); err != nil {
		return nil, err
	}
	return view.Prompt(), nil
}
