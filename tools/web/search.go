package web

import (
	"context"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Tangerg/scope/tools/internal/toolinput"

	"golang.org/x/net/idna"

	"github.com/Tangerg/scope/core/timestamp"
	"github.com/Tangerg/scope/jsonschema"
)

const (
	maxSearchResults = 20
	maxDomainFilters = 20
	// DNS limits from RFC 1035, applied to the ASCII form of a domain.
	maxDomainLength           = 253
	maxDomainLabelLength      = 63
	siteQueryOperator         = "site:"
	negativeSiteQueryOperator = "-site:"
	queryDisjunction          = " OR "
)

// Recency limits results to the last hour, day, week, month, or year. The zero
// value sets no limit.
type Recency string

const (
	RecencyHour  Recency = "hour"
	RecencyDay   Recency = "day"
	RecencyWeek  Recency = "week"
	RecencyMonth Recency = "month"
	RecencyYear  Recency = "year"
)

var recencyVocabulary = [...]Recency{RecencyHour, RecencyDay, RecencyWeek, RecencyMonth, RecencyYear}

func (Recency) JSONSchemaEnum() []string {
	values := make([]string, len(recencyVocabulary))
	for index, value := range recencyVocabulary {
		values[index] = string(value)
	}
	return values
}

func (r Recency) Validate() error {
	if r == "" || slices.Contains(recencyVocabulary[:], r) {
		return nil
	}
	return ErrInvalidRecency
}

type SearchRequest struct {
	Query string `json:"query" jsonschema:"minLength=1" jsonschema_description:"Non-empty web search query. Include the current year when asking for the latest information."`

	MaxResults int `json:"max_results,omitzero" jsonschema_description:"Maximum results to return within the supported search limit. Omit to use the configured search default (typically 5-10)."`

	AllowedDomains []string `json:"allowed_domains,omitempty" jsonschema_description:"Only include results from the allowed domains (bare domain names, no protocol). Mutually exclusive with blocked_domains."`

	BlockedDomains []string `json:"blocked_domains,omitempty" jsonschema_description:"Exclude results from these domains (bare domain names, no protocol). Mutually exclusive with allowed_domains."`

	Recency Recency `json:"recency,omitempty" jsonschema_description:"Optional time window: hour, day, week, month, or year."`
}

// Prepare returns a normalized copy of the request, or an error if it is
// invalid.
func (s *SearchRequest) Prepare() (*SearchRequest, error) {
	if s == nil {
		return nil, ErrMissingSearchRequest
	}
	prepared := *s
	prepared.Query = strings.TrimSpace(s.Query)
	if err := prepared.validateQuery(); err != nil {
		return nil, err
	}
	allowed, blocked, err := prepared.normalizeFilters()
	if err != nil {
		return nil, err
	}
	prepared.AllowedDomains, prepared.BlockedDomains = allowed, blocked
	if err := prepared.Recency.Validate(); err != nil {
		return nil, err
	}
	return &prepared, nil
}

func (s *SearchRequest) Validate() error {
	_, err := s.Prepare()
	return toolinput.Rejection(err)
}

func (s *SearchRequest) validateQuery() error {
	if !utf8.ValidString(s.Query) {
		return fmt.Errorf("%w: query must be valid UTF-8", ErrInvalidQuery)
	}
	if strings.TrimSpace(s.Query) == "" {
		return ErrEmptyQuery
	}
	if s.MaxResults < 0 || s.MaxResults > maxSearchResults {
		return ErrInvalidMaxResults
	}
	return nil
}

func (s *SearchRequest) normalizeFilters() (allowed, blocked []string, err error) {
	if len(s.AllowedDomains) > 0 && len(s.BlockedDomains) > 0 {
		return nil, nil, ErrDomainsBothSides
	}
	if len(s.AllowedDomains) > maxDomainFilters || len(s.BlockedDomains) > maxDomainFilters {
		return nil, nil, ErrTooManyDomains
	}
	allowed, err = normalizeDomains(s.AllowedDomains)
	if err != nil {
		return nil, nil, err
	}
	blocked, err = normalizeDomains(s.BlockedDomains)
	if err != nil {
		return nil, nil, err
	}
	return allowed, blocked, nil
}

func normalizeDomains(domains []string) ([]string, error) {
	normalized := make([]string, 0, len(domains))
	seen := make(map[string]struct{}, len(domains))
	for _, raw := range domains {
		domain, err := normalizeDomain(raw)
		if err != nil {
			return nil, err
		}
		if _, exists := seen[domain]; exists {
			continue
		}
		seen[domain] = struct{}{}
		normalized = append(normalized, domain)
	}
	return normalized, nil
}

func normalizeDomain(raw string) (string, error) {
	domain := strings.TrimSuffix(strings.TrimSpace(raw), ".")
	if domain == "" || strings.ContainsAny(domain, "/?#@*") || strings.Contains(domain, ":") {
		return "", fmt.Errorf("%w: %q", ErrInvalidDomain, raw)
	}
	if address, err := netip.ParseAddr(domain); err == nil {
		return address.String(), nil
	}
	ascii, err := idna.Lookup.ToASCII(domain)
	if err != nil {
		return "", fmt.Errorf("%w: %q: %w", ErrInvalidDomain, raw, err)
	}
	ascii = strings.ToLower(strings.TrimSuffix(ascii, "."))
	if len(ascii) > maxDomainLength {
		return "", fmt.Errorf("%w: %q", ErrInvalidDomain, raw)
	}
	for _, label := range strings.Split(ascii, ".") {
		if !validDomainLabel(label) {
			return "", fmt.Errorf("%w: %q", ErrInvalidDomain, raw)
		}
	}
	return ascii, nil
}

func validDomainLabel(label string) bool {
	if label == "" || len(label) > maxDomainLabelLength || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for _, character := range label {
		if (character < 'a' || character > 'z') && (character < '0' || character > '9') && character != '-' {
			return false
		}
	}
	return true
}

// QueryWithSiteOperators returns Query followed by site: and -site: operators
// for the domain filters, for a provider that has no such filters.
func (s *SearchRequest) QueryWithSiteOperators() string {
	if s == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString(s.Query)
	var allowed []string
	for _, domain := range s.AllowedDomains {
		if domain != "" {
			allowed = append(allowed, siteQueryOperator+domain)
		}
	}
	if len(allowed) == 1 {
		fmt.Fprintf(&b, " %s", allowed[0])
	} else if len(allowed) > 1 {
		fmt.Fprintf(&b, " (%s)", strings.Join(allowed, queryDisjunction))
	}
	for _, domain := range s.BlockedDomains {
		if domain != "" {
			fmt.Fprintf(&b, " %s%s", negativeSiteQueryOperator, domain)
		}
	}
	return b.String()
}

type SearchResult struct {
	Title      string `json:"title"`
	URL        string `json:"url"`
	Snippet    string `json:"snippet"`
	FaviconURL string `json:"favicon_url,omitempty"`
	// PublishedTime is zero if unknown. A modification or crawl date does not
	// count.
	PublishedTime time.Time `json:"published_time,omitzero"`
	Source        string    `json:"source,omitempty"`
}

func (s *SearchResult) Validate() error {
	if s == nil {
		return fmt.Errorf("%w: result is nil", ErrInvalidSearchResponse)
	}
	if !isHTTPURL(s.URL) {
		return fmt.Errorf("%w: result has invalid URL %q", ErrInvalidSearchResponse, s.URL)
	}
	for _, field := range []struct{ name, value string }{
		{"title", s.Title},
		{"snippet", s.Snippet},
		{"favicon_url", s.FaviconURL},
		{"source", s.Source},
	} {
		if !utf8.ValidString(field.value) {
			return fmt.Errorf("%w: result %s must be valid UTF-8", ErrInvalidSearchResponse, field.name)
		}
	}
	if err := timestamp.Validate(s.PublishedTime); err != nil {
		return fmt.Errorf("%w: published_time: %w", ErrInvalidSearchResponse, err)
	}
	return nil
}

// SearchResponse is the output of the search tool.
type SearchResponse struct {
	// Query is the query of the request, which can differ from what the
	// provider received.
	Query   string          `json:"query"`
	Results []*SearchResult `json:"results"`
}

// NewSearchResponse returns the output of the search tool for a request from
// [SearchRequest.Prepare] and the results that a [Searcher] returned.
func NewSearchResponse(prepared *SearchRequest, results []*SearchResult) (*SearchResponse, error) {
	if prepared.MaxResults > 0 && len(results) > prepared.MaxResults {
		return nil, fmt.Errorf("%w: returned %d results, maximum is %d", ErrInvalidSearchResponse, len(results), prepared.MaxResults)
	}
	for index, result := range results {
		if err := result.Validate(); err != nil {
			return nil, fmt.Errorf("web: result %d: %w", index, err)
		}
	}
	return &SearchResponse{Query: prepared.Query, Results: results}, nil
}

// Searcher searches the web for [NewSearchTool].
type Searcher interface {
	// Search returns results that the caller owns. It refuses a field that it
	// does not support instead of ignoring it.
	Search(ctx context.Context, request *SearchRequest) ([]*SearchResult, error)
}

func (SearchRequest) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{
		"max_results":     {Minimum: new(float64(1)), Maximum: new(float64(maxSearchResults))},
		"allowed_domains": {MaxItems: new(uint64(maxDomainFilters))},
		"blocked_domains": {MaxItems: new(uint64(maxDomainFilters))},
	}}
}
