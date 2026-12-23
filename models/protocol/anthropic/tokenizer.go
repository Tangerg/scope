package anthropic

import (
	"context"
	"errors"

	anthropicsdk "github.com/anthropics/anthropic-sdk-go/v2"

	"github.com/Tangerg/scope/core/tokenizer"
)

var _ tokenizer.TextCounter = (*TextCounter)(nil)

// TextCounter is a [tokenizer.TextCounter] that asks the provider for every
// count.
type TextCounter struct {
	api   *api
	model string
}

// CountText returns the input tokens of a request whose only message is text
// from the user.
func (t *TextCounter) CountText(ctx context.Context, text string) (int, error) {
	tokens, err := t.api.countTokens(ctx, anthropicsdk.MessageCountTokensParams{
		Model: anthropicsdk.Model(t.model),
		Messages: []anthropicsdk.MessageParam{
			anthropicsdk.NewUserMessage(anthropicsdk.NewTextBlock(text)),
		},
	})
	if err != nil {
		return 0, err
	}
	count := int(tokens)
	if int64(count) != tokens {
		return 0, errors.New("anthropic: input_tokens count exceeds int")
	}
	return count, nil
}
