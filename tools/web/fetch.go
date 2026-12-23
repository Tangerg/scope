package web

import (
	"context"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/tools/internal/toolinput"
)

const (
	httpScheme  = "http"
	httpsScheme = "https"
)

type ContentFormat string

const (
	// FormatMarkdown is the default.
	FormatMarkdown ContentFormat = "markdown"
	FormatHTML     ContentFormat = "html"
	FormatText     ContentFormat = "text"
)

var contentFormatVocabulary = [...]ContentFormat{FormatMarkdown, FormatHTML, FormatText}

func (ContentFormat) JSONSchemaEnum() []string {
	values := make([]string, len(contentFormatVocabulary))
	for index, value := range contentFormatVocabulary {
		values[index] = string(value)
	}
	return values
}

func (c ContentFormat) Validate() error {
	if c == "" || slices.Contains(contentFormatVocabulary[:], c) {
		return nil
	}
	return ErrInvalidFormat
}

func (c ContentFormat) Normalize() (ContentFormat, error) {
	if c == "" {
		c = FormatMarkdown
	}
	if err := c.Validate(); err != nil {
		return "", err
	}
	return c, nil
}

type FetchRequest struct {
	URL string `json:"url" jsonschema:"minLength=1" jsonschema_description:"Absolute http(s) URL of the page to fetch."`

	Format ContentFormat `json:"format,omitempty" jsonschema_description:"Content format: markdown (default and best for readable structure), html, or text."`
}

// Prepare returns a normalized copy of the request, or an error if it is
// invalid.
func (f *FetchRequest) Prepare() (*FetchRequest, error) {
	if f == nil {
		return nil, ErrMissingFetchRequest
	}
	prepared := *f
	prepared.URL = strings.TrimSpace(f.URL)
	if prepared.URL == "" {
		return nil, ErrEmptyURL
	}
	if !isHTTPURL(prepared.URL) {
		return nil, ErrInvalidURL
	}
	format, err := f.Format.Normalize()
	if err != nil {
		return nil, err
	}
	prepared.Format = format
	return &prepared, nil
}

func (f *FetchRequest) Validate() error {
	_, err := f.Prepare()
	return toolinput.Rejection(err)
}

func isHTTPURL(raw string) bool {
	if !utf8.ValidString(raw) {
		return false
	}
	parsed, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && parsed.Hostname() != "" && (parsed.Scheme == httpScheme || parsed.Scheme == httpsScheme)
}

// FetchResponse is the output of the fetch tool.
type FetchResponse struct {
	Content string        `json:"content"`
	Format  ContentFormat `json:"format"`
}

// NewFetchResponse returns the output of the fetch tool for a request from
// [FetchRequest.Prepare] and the content that a [Fetcher] returned.
func NewFetchResponse(prepared *FetchRequest, content string) (*FetchResponse, error) {
	if !utf8.ValidString(content) {
		return nil, fmt.Errorf("%w: content must be valid UTF-8", ErrInvalidFetchResponse)
	}
	return &FetchResponse{Content: content, Format: prepared.Format}, nil
}

// Fetcher fetches pages for [NewFetchTool].
type Fetcher interface {
	// Fetch returns the content of request.URL in request.Format. The content
	// may be empty.
	Fetch(ctx context.Context, request *FetchRequest) (string, error)
}
