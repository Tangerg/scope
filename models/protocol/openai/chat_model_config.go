package openai

import (
	"fmt"
	"net/http"

	corechat "github.com/Tangerg/scope/core/chat"
)

// ChatModelConfig configures [ChatCompletions] or [Responses]. A nil MaxRetries
// selects the default of the SDK, and zero sends every request once.
type ChatModelConfig struct {
	APIKey         string
	DefaultOptions corechat.Options
	BaseURL        string
	HTTPClient     *http.Client
	Headers        http.Header
	MaxRetries     *int
}

func (c ChatModelConfig) Validate() error {
	if _, _, err := c.api().admit(); err != nil {
		return err
	}
	if err := c.DefaultOptions.Validate(); err != nil {
		return fmt.Errorf("openai: DefaultOptions: %w", err)
	}
	return nil
}

func (c ChatModelConfig) api() apiConfig {
	return apiConfig{APIKey: c.APIKey, BaseURL: c.BaseURL, HTTPClient: c.HTTPClient, Headers: c.Headers, MaxRetries: c.MaxRetries}
}
