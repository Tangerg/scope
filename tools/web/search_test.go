package web

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/tool"
)

type fakeSearcher struct {
	last    *SearchRequest
	results []*SearchResult
	err     error
}

func (f *fakeSearcher) Search(_ context.Context, req *SearchRequest) ([]*SearchResult, error) {
	f.last = req
	if f.err != nil {
		return nil, f.err
	}
	return f.results, nil
}

func TestSearchNewTool_NilSearcher(t *testing.T) {
	for _, searcher := range []Searcher{nil, (*fakeSearcher)(nil)} {
		if _, err := NewSearchTool(searcher); !errors.Is(err, ErrMissingSearcher) {
			t.Fatalf("NewSearchTool(%#v) error = %v, want ErrMissingSearcher", searcher, err)
		}
	}
}

func TestSearchTool_Call_HappyPath(t *testing.T) {
	searcher := &fakeSearcher{
		results: []*SearchResult{
			{Title: "Cats", URL: "https://example.com/cats", Snippet: "purr"},
		},
	}
	searchTool := mustSearchTool(t, searcher)

	output, err := invokeTestTool(t.Context(), searchTool, `{"query":"kittens","max_results":3,"recency":"week"}`)
	if err != nil {
		t.Fatalf("Call: %v", err)
	}
	var resp SearchResponse
	if err := jsonv2.Unmarshal(output.Details, &resp); err != nil {
		t.Fatalf("Unmarshal: %v\nbody=%s", err, output.Details)
	}
	if resp.Query != "kittens" {
		t.Errorf("SearchResponse.Query = %q", resp.Query)
	}
	if len(resp.Results) != 1 || resp.Results[0].Title != "Cats" {
		t.Errorf("SearchResponse.Results = %+v", resp.Results)
	}

	if searcher.last == nil {
		t.Fatal("searcher.Search not called")
	}
	if searcher.last.Query != "kittens" {
		t.Errorf("searcher got query %q", searcher.last.Query)
	}
	if searcher.last.MaxResults != 3 {
		t.Errorf("MaxResults forwarded = %d, want 3", searcher.last.MaxResults)
	}
	if searcher.last.Recency != RecencyWeek {
		t.Errorf("Recency forwarded = %q, want week", searcher.last.Recency)
	}
}

func TestSearchResponseOwnsQueryAndResultLimit(t *testing.T) {
	prepared, err := (&SearchRequest{Query: " scope ", MaxResults: 1}).Prepare()
	if err != nil {
		t.Fatal(err)
	}
	results := []*SearchResult{{URL: "https://example.com/a"}}
	response, err := NewSearchResponse(prepared, results)
	if err != nil || response.Query != "scope" {
		t.Fatalf("response=%+v error=%v", response, err)
	}
	results = append(results, &SearchResult{URL: "https://example.com/b"})
	if _, err = NewSearchResponse(prepared, results); !errors.Is(err, ErrInvalidSearchResponse) {
		t.Fatalf("excess results accepted: %v", err)
	}
	searchTool, err := NewSearchTool(&fakeSearcher{results: results})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = invokeTestTool(t.Context(), searchTool, `{"query":"scope","max_results":1}`); !errors.Is(settledCause(err), ErrInvalidSearchResponse) {
		t.Fatalf("tool accepted excess results: %v", err)
	}
	prepared.MaxResults = 0
	if _, err = NewSearchResponse(prepared, results); err != nil {
		t.Fatalf("provider default rejected: %v", err)
	}
}

func TestSearchTool_Call_EmptyQuery(t *testing.T) {
	searcher := &fakeSearcher{}
	searchTool := mustSearchTool(t, searcher)
	if _, err := invokeTestTool(t.Context(), searchTool, `{"query":""}`); err == nil {
		t.Fatal("Call empty query: want schema admission error")
	}
	_, err := invokeTestTool(t.Context(), searchTool, `{"query":"   "}`)
	rejection, public := tool.ClassifyInputRejection(err)
	if !public || !errors.Is(err, tool.ErrInvalidInvocation) || !errors.Is(rejection.Cause(), ErrEmptyQuery) {
		t.Fatalf("Call blank query: err = %v, want admission rejection wrapping ErrEmptyQuery", err)
	}
	if searcher.last != nil {
		t.Error("blank query reached the searcher")
	}
}

func TestSearchTool_Call_EnforcesAdvertisedContract(t *testing.T) {
	searcher := &fakeSearcher{}
	searchTool := mustSearchTool(t, searcher)
	for _, arguments := range []string{
		`{"query":"runtime","limit":3}`,
		`{"query":"runtime","max_results":21}`,
		`{"query":"runtime","recency":"recent"}`,
		`{bad json`,
	} {
		searcher.last = nil
		if _, err := invokeTestTool(t.Context(), searchTool, arguments); err == nil {
			t.Errorf("Call(%s): want contract error", arguments)
		}
		if searcher.last != nil {
			t.Errorf("Call(%s): invalid arguments reached searcher", arguments)
		}
	}
}

func TestSearchTool_Call_DomainsMutuallyExclusive(t *testing.T) {
	searcher := &fakeSearcher{}
	searchTool := mustSearchTool(t, searcher)
	_, err := invokeTestTool(t.Context(), searchTool,
		`{"query":"x","allowed_domains":["a.com"],"blocked_domains":["b.com"]}`)
	rejection, public := tool.ClassifyInputRejection(err)
	if !public || !errors.Is(err, tool.ErrInvalidInvocation) || !errors.Is(rejection.Cause(), ErrDomainsBothSides) {
		t.Fatalf("err = %v, want admission rejection wrapping ErrDomainsBothSides", err)
	}
	if searcher.last != nil {
		t.Error("rejected request reached the searcher")
	}
}

func TestSearchToolRejectsInvalidProviderResponse(t *testing.T) {
	for _, results := range [][]*SearchResult{
		{nil},
		{{URL: "not-a-url"}},
		{{URL: "http://:80/page"}},
	} {
		searchTool, err := NewSearchTool(&fakeSearcher{results: results})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := invokeTestTool(t.Context(), searchTool, `{"query":"query"}`); err == nil {
			t.Fatalf("provider results %#v were accepted", results)
		}
	}
}

func TestSearchRequest_QueryWithSiteOperators(t *testing.T) {
	cases := []struct {
		name    string
		query   string
		allowed []string
		blocked []string
		want    string
	}{
		{"plain", "kittens", nil, nil, "kittens"},
		{"allow one", "kittens", []string{"reddit.com"}, nil, "kittens site:reddit.com"},
		{"allow many", "kittens", []string{"a.com", "b.com"}, nil, "kittens (site:a.com OR site:b.com)"},
		{"allow many with empty entries", "x", []string{"", "a.com", "", "b.com", ""}, nil, "x (site:a.com OR site:b.com)"},
		{"block many", "x", nil, []string{"a.com", "b.com"}, "x -site:a.com -site:b.com"},
		{"block one", "kittens", nil, []string{"pinterest.com"}, "kittens -site:pinterest.com"},
		{"both (caller filters)", "x", []string{"a"}, []string{"b"}, "x site:a -site:b"},
		{"skip empty strings", "x", []string{"", "a", ""}, []string{""}, "x site:a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := &SearchRequest{Query: tc.query, AllowedDomains: tc.allowed, BlockedDomains: tc.blocked}
			got := request.QueryWithSiteOperators()
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSearchRequestPrepareReturnsOwnedNormalizedCopy(t *testing.T) {
	original := &SearchRequest{
		Query:          "  scope  ",
		AllowedDomains: []string{"example.com"},
	}
	if err := original.Validate(); err != nil {
		t.Fatal(err)
	}
	prepared, err := original.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	prepared.AllowedDomains[0] = "changed.example"

	if prepared.Query != "scope" {
		t.Fatalf("prepared query = %q, want scope", prepared.Query)
	}
	if original.Query != "  scope  " || original.AllowedDomains[0] != "example.com" {
		t.Fatalf("Prepare mutated its input: %#v", original)
	}
}

func TestSearchRequestPrepareNormalizesDomains(t *testing.T) {
	request := &SearchRequest{
		Query:          "scope",
		AllowedDomains: []string{" BÜCHER.example. ", "xn--bcher-kva.example"},
	}
	prepared, err := request.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	if len(prepared.AllowedDomains) != 1 || prepared.AllowedDomains[0] != "xn--bcher-kva.example" {
		t.Fatalf("allowed domains = %v", prepared.AllowedDomains)
	}
	for _, domain := range []string{"", "https://example.com", "example.com:443", "*.example.com", "bad..example"} {
		err := (&SearchRequest{Query: "scope", AllowedDomains: []string{domain}}).Validate()
		rejection, public := tool.ClassifyInputRejection(err)
		if !public || !errors.Is(rejection.Cause(), ErrInvalidDomain) {
			t.Fatalf("domain %q error = %v, want ErrInvalidDomain", domain, err)
		}
	}
}

func TestSearchRecency_Validate(t *testing.T) {
	if err := RecencyWeek.Validate(); err != nil {
		t.Fatalf("RecencyWeek.Validate() error = %v", err)
	}
	if err := Recency("recent").Validate(); !errors.Is(err, ErrInvalidRecency) {
		t.Fatalf("Recency(recent).Validate() error = %v, want ErrInvalidRecency", err)
	}
}

func TestSearchTool_Call_DomainsForwarded(t *testing.T) {
	searcher := &fakeSearcher{}
	searchTool := mustSearchTool(t, searcher)
	if _, err := invokeTestTool(t.Context(), searchTool,
		`{"query":"x","allowed_domains":["github.com","stackoverflow.com"]}`); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if got := searcher.last.AllowedDomains; !slices.Equal(got, []string{"github.com", "stackoverflow.com"}) {
		t.Errorf("AllowedDomains forwarded = %v", got)
	}
}

func mustSearchTool(t *testing.T, port Searcher) tool.Tool {
	t.Helper()
	searchTool, err := NewSearchTool(port)
	if err != nil {
		t.Fatal(err)
	}
	return searchTool
}
