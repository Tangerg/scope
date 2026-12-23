package vectara

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/Tangerg/scope/httpguard"
)

const (
	Provider                = "vectara"
	DefaultLimit            = 5
	maximumResults          = 100
	BaseURL                 = "https://api.vectara.io"
	DefaultMaxResponseBytes = int64(16 * 1024 * 1024)
	apiVersion              = "v2"
	nativeFilterMaxRunes    = 8000
	nativeCorpusKeyMaxBytes = 50
	nativeDocumentType      = "core"
	nativeTextResultType    = "text"
	nativeRerankerNone      = "none"
)

type Config struct {
	BaseURL   string
	APIKey    string
	CorpusKey string
	// AllowedDocumentIDs lists the documents that can be read, created, and
	// deleted. Nil allows all of them, and an empty slice none.
	AllowedDocumentIDs []string
	// Limit bounds the passages of a query. Zero selects [DefaultLimit].
	Limit int
	// HTTPClient is that of [httpguard.Config].
	HTTPClient       *http.Client
	MaxResponseBytes int64
}

func (c Config) Validate() error {
	if err := c.validateConnection(); err != nil {
		return err
	}
	_, err := bindScope(c.AllowedDocumentIDs)
	return err
}

func validCorpusKey(key string) bool {
	if key == "" || len(key) > nativeCorpusKeyMaxBytes {
		return false
	}
	for _, char := range key {
		allowed := char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '_' || char == '-' || char == '='
		if !allowed {
			return false
		}
	}
	return true
}

func (c Config) validateConnection() error {
	if _, err := httpguard.ParseBaseURL(cmp.Or(c.BaseURL, BaseURL)); err != nil {
		return errors.New("vectara: BaseURL must be an HTTP origin or base path without user info, query or fragment")
	}
	if strings.TrimSpace(c.APIKey) == "" {
		return errors.New("vectara: APIKey is required")
	}
	if !validCorpusKey(c.CorpusKey) {
		return errors.New("vectara: invalid CorpusKey")
	}
	if c.Limit < 0 || c.Limit > maximumResults {
		return fmt.Errorf("vectara: Limit must be in [0,%d]", maximumResults)
	}
	if c.MaxResponseBytes < 0 {
		return errors.New("vectara: MaxResponseBytes must not be negative")
	}
	return nil
}
