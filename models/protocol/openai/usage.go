package openai

import (
	"errors"
	"fmt"
	"strconv"

	sdkopenai "github.com/openai/openai-go/v4"
	"github.com/openai/openai-go/v4/packages/respjson"
	"github.com/openai/openai-go/v4/responses"

	"github.com/Tangerg/scope/core/chat"
)

func optionalCount(field respjson.Field) (*int64, error) {
	if !present(field) {
		return nil, nil
	}
	value, err := strconv.ParseInt(field.Raw(), 10, 64)
	if err != nil || value < 0 {
		return nil, errors.New("expected a nonnegative integer token count")
	}
	return &value, nil
}

func mapUsage(u sdkopenai.CompletionUsage) (*chat.Usage, error) {
	return projectUsage(u.JSON.PromptTokens, u.JSON.CompletionTokens, u.CompletionTokensDetails.JSON.ReasoningTokens, u.PromptTokensDetails.JSON.CachedTokens, u.PromptTokensDetails.JSON.CacheWriteTokens)
}

func responsesUsage(u responses.ResponseUsage) (*chat.Usage, error) {
	return projectUsage(u.JSON.InputTokens, u.JSON.OutputTokens, u.OutputTokensDetails.JSON.ReasoningTokens, u.InputTokensDetails.JSON.CachedTokens, u.InputTokensDetails.JSON.CacheWriteTokens)
}

func projectUsage(input, output, reasoning, read, write respjson.Field) (*chat.Usage, error) {
	var in, out *int64
	usage := &chat.Usage{}
	for _, field := range []struct {
		name   string
		native respjson.Field
		dest   **int64
	}{
		{"input", input, &in}, {"output", output, &out}, {"reasoning", reasoning, &usage.ReasoningTokens},
		{"cache read", read, &usage.CacheReadInputTokens}, {"cache write", write, &usage.CacheWriteInputTokens},
	} {
		value, err := optionalCount(field.native)
		if err != nil {
			return nil, fmt.Errorf("%w: openai: %w: %s tokens: %w", chat.ErrInvalidResponse, chat.ErrInvalidUsage, field.name, err)
		}
		*field.dest = value
	}
	if in == nil || out == nil {
		return nil, nil
	}
	usage.InputTokens, usage.OutputTokens = *in, *out
	return usage, nil
}
