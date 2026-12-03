package web

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"
	"time"
)

func TestWebRejectsUnencodableOwnedText(t *testing.T) {
	if _, err := (&SearchRequest{Query: "\xff"}).Prepare(); err == nil {
		t.Fatal("accepted invalid query UTF-8")
	}
	if _, err := (&FetchRequest{URL: "https://example.test/\xff"}).Prepare(); !errors.Is(err, ErrInvalidURL) {
		t.Fatalf("Prepare() = %v", err)
	}
	if _, validationErr := NewFetchResponse(&FetchRequest{URL: "https://example.test", Format: FormatText}, "\xff"); !errors.Is(validationErr, ErrInvalidFetchResponse) {
		t.Fatalf("fetch response = %v", validationErr)
	}
	for _, mutate := range []func(*SearchResult){
		func(s *SearchResult) { s.Title = "\xff" },
		func(s *SearchResult) { s.URL = "https://example.test/\xff" },
		func(s *SearchResult) { s.Snippet = "\xff" },
		func(s *SearchResult) { s.FaviconURL = "\xff" },
		func(s *SearchResult) { s.Source = "\xff" },
	} {
		result := &SearchResult{URL: "https://example.test"}
		mutate(result)
		if _, validationErr := NewSearchResponse(&SearchRequest{Query: "query"}, []*SearchResult{result}); !errors.Is(validationErr, ErrInvalidSearchResponse) {
			t.Fatalf("result %+v = %v", result, validationErr)
		}
	}
}

func TestSearchRejectsLossyPublishedTimeBeforeToolCompletion(t *testing.T) {
	for _, value := range []time.Time{
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("seconds", 43)),
		time.Date(2026, 1, 1, 0, 0, 0, 0, time.FixedZone("seconds", -43)),
		time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC),
	} {
		searcher := &fakeSearcher{results: []*SearchResult{{URL: "https://example.test", PublishedTime: value}}}
		tool, err := NewSearchTool(searcher)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := invokeTestTool(t.Context(), tool, `{"query":"query"}`); !errors.Is(settledCause(err), ErrInvalidSearchResponse) {
			t.Fatalf("Call() = %v for %v", err, value)
		}
	}
}

func TestSearchPreservesTextAndPublishedInstant(t *testing.T) {
	value := "来源\x00é"
	published := time.Date(2026, 1, 1, 0, 0, 0, 123456789, time.FixedZone("minutes", 8*60*60))
	response, err := NewSearchResponse(&SearchRequest{Query: value}, []*SearchResult{{URL: "https://example.test", Title: value, Snippet: value, Source: value, FaviconURL: value, PublishedTime: published}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := jsonv2.Marshal(response)
	if err != nil {
		t.Fatal(err)
	}
	var decoded SearchResponse
	if decodeErr := jsonv2.Unmarshal(encoded, &decoded); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	result := decoded.Results[0]
	if decoded.Query != value || result.Title != value || result.Snippet != value || result.Source != value || result.FaviconURL != value || !result.PublishedTime.Equal(published) {
		t.Fatal("search facts changed during encoding")
	}
	for _, content := range []string{"", value} {
		if _, validationErr := NewFetchResponse(&FetchRequest{URL: "https://example.test", Format: FormatText}, content); validationErr != nil {
			t.Fatal(validationErr)
		}
	}
}
