package session

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
)

type Summarizer interface {
	Summarize(context.Context, []chat.Message) (string, error)
}

type SummarizerFunc func(context.Context, []chat.Message) (string, error)

func (s SummarizerFunc) Summarize(ctx context.Context, messages []chat.Message) (string, error) {
	return s(ctx, messages)
}

type CompactorConfig struct {
	Store      ContextStore
	Summarizer Summarizer
	KeepTurns  int
}

// Compactor replaces all turns of a conversation but the last KeepTurns with a
// summary.
type Compactor struct{ config CompactorConfig }

func NewCompactor(config CompactorConfig) (*Compactor, error) {
	if lo.IsNil(config.Store) || lo.IsNil(config.Summarizer) || config.KeepTurns < 1 {
		return nil, fmt.Errorf("session: compactor requires a store, a summarizer and at least one retained turn")
	}
	return &Compactor{config: config}, nil
}

// Compact reports whether there was a turn to summarize. If the conversation
// changes while the summary is made, Compact returns [ErrContextConflict] and
// stores nothing.
func (c *Compactor) Compact(ctx context.Context, id ConversationID) (bool, error) {
	view, err := c.config.Store.View(ctx, id)
	if err != nil {
		return false, err
	}
	if err = view.ValidateBoundary(); err != nil {
		return false, err
	}
	firstKept, turns := 0, 0
	for index := len(view.Messages) - 1; index >= 0; index-- {
		if view.Messages[index].Role == chat.RoleUser {
			turns++
			if turns == c.config.KeepTurns {
				firstKept = index
				break
			}
		}
	}
	if firstKept == 0 {
		return false, nil
	}
	expected := view.Revision()
	covered := expected.Covered + Cursor(firstKept)
	if err = view.validatePrefix(covered); err != nil {
		return false, err
	}
	view.Messages = view.Messages[:firstKept:firstKept]
	text, err := c.config.Summarizer.Summarize(ctx, view.Prompt())
	if err != nil {
		return false, err
	}
	summary, err := NewSummary(covered, text)
	if err != nil {
		return false, err
	}
	if err := c.config.Store.Compact(ctx, id, expected, summary); err != nil {
		return false, err
	}
	return true, nil
}
