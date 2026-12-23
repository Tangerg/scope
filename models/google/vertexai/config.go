package vertexai

import (
	"errors"
	"fmt"
	"net/http"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/models/google/internal/protocol"
)

// ClientConfig selects a project and a location of Vertex AI. An empty BaseURL
// selects the endpoint of the location, unless the environment variable
// GOOGLE_VERTEX_BASE_URL names another. A nil HTTPClient uses Application
// Default Credentials, and any other client must add the credentials itself.
type ClientConfig struct {
	Project    string
	Location   string
	BaseURL    string
	HTTPClient *http.Client
}

func (c ClientConfig) protocol() protocol.ClientConfig {
	return protocol.ClientConfig{
		Backend: genai.BackendVertexAI, Project: c.Project, Location: c.Location,
		BaseURL: c.BaseURL, HTTPClient: c.HTTPClient,
	}
}

type configOptions interface {
	Validate() error
}

func (c ClientConfig) Validate() error {
	if c.Project == "" {
		return errors.New("vertexai: project is required")
	}
	if c.Location == "" {
		return errors.New("vertexai: location is required")
	}
	return nil
}

func (c ClientConfig) validateOptions(options configOptions) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if err := options.Validate(); err != nil {
		return fmt.Errorf("vertexai: DefaultOptions: %w", err)
	}
	return nil
}
