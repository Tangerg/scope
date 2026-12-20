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

// End returns the furthest cursor a page can reach at this head.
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

// Next checks a reader's progress against the request. Short pages advance
// only by the number of messages actually delivered.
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

// RangeReader reads one bounded page of original history, including messages
// covered by compaction. Head cannot regress while the conversation is open.
// A page must make progress whenever the requested cursor precedes Head.
type RangeReader interface {
	ReadRange(context.Context, ConversationID, Range) (Page, error)
}

// ViewRevision identifies the exact source and compaction boundary a
// summarizer observed. Both coordinates participate in compare-and-set.
type ViewRevision struct {
	Head    Cursor
	Covered Cursor
}

const maxSummaryBytes = 64 << 10

// Summary binds a compacted prefix to its text. The zero value covers no history.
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

// ContextView contains exactly the messages following the summarized prefix.
type ContextView struct {
	Summary  Summary
	Messages []chat.Message
}

func (c ContextView) Revision() ViewRevision {
	return ViewRevision{Head: c.Summary.covered + Cursor(len(c.Messages)), Covered: c.Summary.covered}
}

// ValidateBoundary checks the join between a summary and its retained history.
// Only raw ranges may begin inside a tool exchange.
func (c ContextView) ValidateBoundary() error {
	if c.Summary.covered == 0 {
		return nil
	}
	if c.Revision().Head < c.Summary.covered {
		return ErrInvalidRange
	}
	return validateTurnStart(c.Messages, 0)
}

// Prompt includes the summary as an assistant message. The returned messages
// share the view's storage. A store hands ownership of each view to its reader.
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

// ValidateCompaction checks the revision and replacement against the current
// view while the store owns the write boundary.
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
	// View transfers detached messages to the caller.
	View(context.Context, ConversationID) (ContextView, error)
	// Compact compares and commits a boundary atomically with respect to
	// subsequent append, clear and compaction operations.
	Compact(context.Context, ConversationID, ViewRevision, Summary) error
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
	if err := view.ValidateBoundary(); err != nil {
		return nil, err
	}
	return view.Prompt(), nil
}
