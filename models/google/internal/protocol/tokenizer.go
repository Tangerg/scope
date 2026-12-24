package protocol

import (
	"context"
	"errors"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/tokenizer"
)

type TextCounterConfig struct {
	Client ClientConfig
	Model  string
}

func (t TextCounterConfig) Validate() error {
	if err := t.Client.Validate(); err != nil {
		return err
	}
	if t.Model == "" {
		return errors.New("google: Model is required")
	}
	return nil
}

var _ tokenizer.TextCounter = (*TextCounter)(nil)

type TextCounter struct {
	api   *api
	model string
}

func NewTextCounter(ctx context.Context, config TextCounterConfig) (*TextCounter, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}

	api, err := newAPI(ctx, config.Client)
	if err != nil {
		return nil, err
	}

	return &TextCounter{api: api, model: config.Model}, nil
}

func (t *TextCounter) CountText(ctx context.Context, text string) (int, error) {
	contents := []*genai.Content{genai.NewContentFromText(text, genai.RoleUser)}
	resp, err := t.api.countTokens(ctx, t.model, contents, nil)
	if err != nil {
		return 0, invocation.FailureOf(err)
	}
	return int(resp.TotalTokens), nil
}
