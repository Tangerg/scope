package index

import (
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/tokenizer"
)

// BatchConfig bounds one embedding request by item count, tokens or both. The
// Writer measures the exact texts it embeds, so a budget needs no reserve for
// formatting it cannot see. The zero value sends every document in one request.
type BatchConfig struct {
	MaxItems int
	Tokens   tokenizer.Limit
}

func (b BatchConfig) validate() error {
	if b.MaxItems < 0 {
		return errors.New("rag/index: batch item limit must not be negative")
	}
	return nil
}

// batches measures each text once and returns ordered slices backed by texts.
// Every text fits its limit; an error returns no slices.
func (b BatchConfig) batches(ctx context.Context, texts []string) ([][]string, error) {
	var groups [][]string
	start, tokens := 0, 0
	for i, text := range texts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, err := b.Tokens.Count(ctx, text)
		if err != nil {
			return nil, fmt.Errorf("rag/index: count text %d: %w", i, err)
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if b.Tokens.Bounded() && n > b.Tokens.Max() {
			return nil, fmt.Errorf("rag/index: text %d costs %d tokens, budget %d", i, n, b.Tokens.Max())
		}
		if i > start && (b.MaxItems > 0 && i-start >= b.MaxItems || b.Tokens.Bounded() && n > b.Tokens.Max()-tokens) {
			groups = append(groups, texts[start:i:i])
			start = i
			tokens = 0
		}
		tokens += n
	}
	if start < len(texts) {
		groups = append(groups, texts[start:len(texts):len(texts)])
	}
	return groups, nil
}
