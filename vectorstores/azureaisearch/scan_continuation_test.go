package azureaisearch

import (
	jsonv2 "encoding/json/v2"
	"net/http"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func TestScanNeverContinuesFromAnInvalidKey(t *testing.T) {
	fixture := newProtocolFixture(t)
	fixture.put(&document.Document{ID: "one' or id gt '", Text: "text"})
	docs, err := fixture.store().Scan(t.Context(), testScanRequest(filter.IsNull("absent")))
	if err == nil || docs != nil || len(fixture.bodies) != 1 {
		t.Fatalf("documents = %v, error = %v after %d requests; want an error after the first", docs, err, len(fixture.bodies))
	}
}

func TestFilteredSearchCompletesNativeScanContinuation(t *testing.T) {
	for _, lateFailure := range []bool{false, true} {
		name := "matching document after empty page"
		if lateFailure {
			name = "invalid metadata after empty page"
		}
		t.Run(name, func(t *testing.T) {
			fixture := newProtocolFixture(t)
			fixture.put(&document.Document{ID: "one", Text: "text", Metadata: rawMetadata(`{"tenant":"one"}`)})
			fixture.scan = func(writer http.ResponseWriter, body metadata.Map) {
				if body.Has("filter") {
					_, _ = writer.Write([]byte(`{"value":[]}`))
					return
				}
				if !body.Has("skip") {
					_, _ = writer.Write([]byte(`{"value":[],"@search.nextPageParameters":{"orderby":"id asc","skip":1,"top":1000}}`))
					return
				}
				row := fixture.rows["one"].Clone()
				if lateFailure {
					if setErr := row.Set(DefaultMetadataField, "invalid JSON"); setErr != nil {
						t.Error(setErr)
					}
				}
				if err := jsonv2.MarshalWrite(writer, struct {
					Value []metadata.Map `json:"value"`
				}{Value: []metadata.Map{row}}); err != nil {
					t.Error(err)
				}
			}
			response, err := fixture.store().Scan(t.Context(), testScanRequest(filter.EQ("tenant", "one")))
			if lateFailure {
				if err == nil || response != nil {
					t.Fatalf("incomplete scan hid invalid metadata: response=%v error=%v", response, err)
				}
				return
			}
			if err != nil || response == nil || len(response) != 1 || response[0].ID != "one" {
				t.Fatalf("scan continuation lost eligible document: response=%v error=%v", response, err)
			}
		})
	}
}
