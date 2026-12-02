package redis

import (
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

func TestUnfilteredSearchOmitsNativeKeyRestriction(t *testing.T) {
	fixture := newProtocolFixture(t)
	store := fixture.store(2)
	if err := store.Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: "one", Text: "text"}, {ID: "two", Text: "text"}})); err != nil {
		t.Fatal(err)
	}
	response, err := fixtureQuery(t.Context(), store, &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query")})
	if err != nil || len(response.Results) != 2 {
		t.Fatalf("unfiltered search: %#v, %v", response, err)
	}
}

func TestNativeSearchEnvelopeRejectsPartialOrDamagedOutput(t *testing.T) {
	for _, fault := range []string{"RESP2", "warning missing", "warning malformed", "timeout", "format", "results missing", "result malformed", "hit error", "field malformed", "late hit", "bad distance", "missing distance"} {
		t.Run(fault, func(t *testing.T) {
			fixture := newProtocolFixture(t)
			store := fixture.store(1)
			if err := store.Upsert(t.Context(), fixtureBatch([]*document.Document{{ID: "one", Text: "text"}})); err != nil {
				t.Fatal(err)
			}
			fields := make(map[string]any)
			for key, value := range fixture.rows[fixturePrefix+"one"] {
				fields[key] = value
			}
			fields[distanceFieldName] = "0"
			hit := map[string]any{"id": fixturePrefix + "one", "extra_attributes": fields}
			reply := map[string]any{"format": "STRING", "warning": []any{}, "total_results": int64(1), "results": []any{hit}}
			fixture.searchReply = reply
			switch fault {
			case "RESP2":
				fixture.searchReply = []any{int64(0)}
			case "warning missing":
				delete(reply, "warning")
			case "warning malformed":
				reply["warning"] = "lost channel"
			case "timeout":
				reply["warning"] = []any{"query timed out"}
			case "format":
				reply["format"] = "EXPAND"
			case "results missing":
				delete(reply, "results")
			case "result malformed":
				reply["results"] = []any{"lost hit"}
			case "hit error":
				hit["error"] = "document is gone"
			case "field malformed":
				fields[metadataField] = nil
			case "late hit":
				reply["total_results"] = int64(2)
				reply["results"] = []any{hit, map[string]any{"id": fixturePrefix + "two", "extra_attributes": map[string]any{contentField: "text"}}}
			case "bad distance":
				fields[distanceFieldName] = "3"
			case "missing distance":
				delete(fields, distanceFieldName)
			}
			options := vectorstore.SearchOptions{TopK: 2}
			response, err := fixtureQuery(t.Context(), store, &vectorstore.Query{Space: fixtureSpace, Values: fixtureVector("query"), Options: options})
			if err == nil || response != nil {
				t.Fatalf("damaged native response succeeded: %#v, %v", response, err)
			}
			if fault == "hit error" && !strings.Contains(err.Error(), "document is gone") {
				t.Fatalf("native hit error disappeared: %v", err)
			}
		})
	}
}
