package vectorstore_test

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

func TestSearchResponseRejectsRepeatedDocumentIdentity(t *testing.T) {
	response := &vectorstore.SearchResponse{Results: []vectorstore.SearchResult{
		{Document: &document.Document{ID: "same", Text: "first"}, Score: 0.9},
		{Document: &document.Document{ID: "same", Text: "second"}, Score: 0.8},
	}}
	var options vectorstore.SearchOptions
	_, encodeErr := jsonv2.Marshal(response)
	const repeated = `{"results":[{"document":{"id":"a","text":"one"},"score":1},{"document":{"id":"a","text":"two"},"score":0}]}`
	var decoded vectorstore.SearchResponse
	for operation, err := range map[string]error{
		"validate":             response.Validate(),
		"validate for options": response.ValidateFor(options),
		"encode":               encodeErr,
		"decode":               jsonv2.Unmarshal([]byte(repeated), &decoded),
	} {
		if !errors.Is(err, vectorstore.ErrInvalidResponse) || !errors.Is(err, vectorstore.ErrDuplicateDocumentID) {
			t.Errorf("%s error = %v, want a duplicate ID in an invalid response", operation, err)
		}
	}
	if len(decoded.Results) != 0 {
		t.Fatal("rejected results changed the response")
	}
	response.Results[1].Document.ID = "different"
	if err := response.ValidateFor(options); err != nil {
		t.Fatalf("distinct identities rejected: %v", err)
	}
}
