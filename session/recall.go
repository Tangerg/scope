package session

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/tool"
)

const maxRecallQueryBytes = 1024

type RecallConfig struct {
	Reader          RangeReader
	Conversation    ConversationID
	MaxScanMessages int
	MaxMatches      int
	MaxExcerptBytes int
}

// Recall searches one host-bound conversation's raw history in original order.
type Recall struct{ config RecallConfig }

func NewRecall(config RecallConfig) (*Recall, error) {
	if err := config.Conversation.Validate(); err != nil {
		return nil, err
	}
	if lo.IsNil(config.Reader) || config.MaxScanMessages <= 0 || config.MaxMatches <= 0 || config.MaxExcerptBytes < utf8.UTFMax {
		return nil, fmt.Errorf("session: recall requires a reader and positive scan, result and excerpt limits")
	}
	return &Recall{config: config}, nil
}

type RecallQuery struct {
	Text  string `json:"text"`
	After Cursor `json:"after,omitzero"`
}

type RecallMatch struct {
	Conversation ConversationID `json:"conversation"`
	Position     Cursor         `json:"position"`
	Excerpt      string         `json:"excerpt"`
}

type RecallResult struct {
	Matches []RecallMatch `json:"matches"`
	Next    Cursor        `json:"next"`
	Head    Cursor        `json:"head"`
}

func (r *Recall) Search(ctx context.Context, query RecallQuery) (RecallResult, error) {
	text := strings.TrimSpace(query.Text)
	if text == "" || len(text) > maxRecallQueryBytes || !utf8.ValidString(text) {
		return RecallResult{}, fmt.Errorf("session: recall requires a bounded, nonempty UTF-8 query")
	}
	pattern, err := regexp.Compile("(?i)" + regexp.QuoteMeta(text))
	if err != nil {
		return RecallResult{}, err
	}
	result := RecallResult{Next: query.After}
	for remaining := r.config.MaxScanMessages; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return RecallResult{}, err
		}
		limit := min(remaining, MaxPageMessages)
		page, err := r.config.Reader.ReadRange(ctx, r.config.Conversation, Range{After: result.Next, Limit: limit})
		if err != nil {
			return RecallResult{}, err
		}
		if remaining == r.config.MaxScanMessages {
			result.Head = page.Head
		}
		if len(page.Messages) > limit || page.Next < result.Next || page.Next-result.Next != Cursor(len(page.Messages)) || page.Next > page.Head {
			return RecallResult{}, ErrInvalidRange
		}
		if page.Head < result.Head || len(page.Messages) == 0 && result.Next < result.Head {
			return RecallResult{}, ErrInvalidRange
		}
		for _, message := range page.Messages {
			result.Next++
			text := message.Text()
			if at := pattern.FindStringIndex(text); at != nil {
				result.Matches = append(result.Matches, RecallMatch{
					Conversation: r.config.Conversation, Position: result.Next, Excerpt: recallExcerpt(text, at[0], r.config.MaxExcerptBytes),
				})
				if len(result.Matches) == r.config.MaxMatches {
					return result, nil
				}
			}
		}
		remaining = int(min(Cursor(remaining-len(page.Messages)), result.Head-result.Next))
	}
	return result, nil
}

func (r *Recall) Tool() (tool.Tool, error) {
	return tool.NewFunc(tool.FuncConfig{Name: "recall_session", Description: "Search original messages in this conversation.", Effect: tool.EffectSafe}, r.Search)
}

func recallExcerpt(text string, matchStart, limit int) string {
	if len(text) <= limit {
		return text
	}
	start := max(0, matchStart-limit/3)
	for !utf8.RuneStart(text[start]) {
		start++
	}
	end := start + min(limit, len(text)-start)
	for end < len(text) && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[start:end]
}
