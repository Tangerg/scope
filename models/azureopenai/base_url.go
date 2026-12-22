package azureopenai

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Tangerg/scope/httpguard"
)

type Config struct {
	APIKey     string
	BaseURL    string
	HTTPClient *http.Client
}

type endpointConfig struct {
	apiKey     string
	baseURL    string
	httpClient *http.Client
}

func (c Config) resolve() (endpointConfig, error) {
	if c.APIKey == "" {
		return endpointConfig{}, errors.New("azureopenai: APIKey is required")
	}
	baseURL, err := normalizeBaseURL(c.BaseURL)
	if err != nil {
		return endpointConfig{}, err
	}
	return endpointConfig{apiKey: c.APIKey, baseURL: baseURL, httpClient: c.HTTPClient}, nil
}

func (c Config) Validate() error {
	_, err := c.resolve()
	return err
}

// resolveEndpoint admits the endpoint and the defaults. Model names are
// deployment names carried in the request body, so a request may supply one.
func (c Config) resolveEndpoint(validateOptions func() error) (endpointConfig, error) {
	endpoint, err := c.resolve()
	if err != nil {
		return endpointConfig{}, err
	}
	if err := validateOptions(); err != nil {
		return endpointConfig{}, fmt.Errorf("azureopenai: DefaultOptions: %w", err)
	}
	return endpoint, nil
}

func normalizeBaseURL(baseURL string) (string, error) {
	if baseURL == "" {
		return "", errors.New("azureopenai: BaseURL is required")
	}
	endpoint, err := httpguard.ParseBaseURL(baseURL)
	if err != nil {
		return "", fmt.Errorf("azureopenai: BaseURL: %w", err)
	}
	parsed := endpoint.URL()
	if !strings.HasSuffix(parsed.Path, "/openai/v1") && !strings.HasSuffix(parsed.Path, "/openai/v1/") {
		return "", errors.New("azureopenai: BaseURL must end with /openai/v1/")
	}
	parsed.Path = strings.TrimSuffix(parsed.Path, "/") + "/"
	return parsed.String(), nil
}
