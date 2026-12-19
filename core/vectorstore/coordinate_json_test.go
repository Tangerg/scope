package vectorstore_test

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func TestVectorJSONRequiresEveryCoordinate(t *testing.T) {
	for _, test := range []struct {
		name   string
		values string
	}{
		{"omitted", ""},
		{"null coordinate", `[null]`},
		{"null after number", `[1,null]`},
		{"null before zero", `[null,0]`},
		{"null vector", `null`},
		{"empty vector", `[]`},
	} {
		t.Run(test.name, func(t *testing.T) {
			valuesMember := ""
			if test.values != "" {
				valuesMember = `,"values":` + test.values
			}
			record := vectorstore.Record{Document: &document.Document{ID: "retained", Text: "text"}, Values: []float64{3, 4}}
			before := vectorstore.Record{Document: record.Document.Clone(), Values: slices.Clone(record.Values)}
			err := jsonv2.Unmarshal([]byte(`{"document":{"id":"new","text":"text"}`+valuesMember+`}`), &record)
			if !errors.Is(err, vectorstore.ErrInvalidRequest) || !errors.Is(err, vector.ErrInvalidCoordinates) || !reflect.DeepEqual(record, before) {
				t.Fatalf("record=%+v error=%v; invalid coordinates must not change the receiver", record, err)
			}
			policy := vectorstore.SearchOptions{TopK: 3, Mode: vectorstore.SearchModeHybrid, Filter: filter.EQ("tenant", "red")}
			query := vectorstore.Query{Space: "retained", Values: []float64{3, 4}, LexicalText: "retained", Options: policy}
			err = jsonv2.Unmarshal([]byte(`{"space":"new","options":{}`+valuesMember+`}`), &query)
			if !errors.Is(err, vectorstore.ErrInvalidRequest) || !errors.Is(err, vector.ErrInvalidCoordinates) ||
				query.Space != "retained" || query.LexicalText != "retained" || query.Options != policy || !slices.Equal(query.Values, []float64{3, 4}) {
				t.Fatalf("query=%+v error=%v; invalid coordinates must not change the receiver", query, err)
			}
			var batch vectorstore.Batch
			err = jsonv2.Unmarshal([]byte(`{"space":"new","records":[{"document":{"id":"doc","text":"text"}`+valuesMember+`}]}`), &batch)
			if !errors.Is(err, vectorstore.ErrInvalidRequest) || !errors.Is(err, vector.ErrInvalidCoordinates) {
				t.Fatalf("batch admitted missing coordinates: %+v, %v", batch, err)
			}
		})
	}
	var query vectorstore.Query
	if err := jsonv2.Unmarshal([]byte(`{"space":"space","values":[0,-0.5,1],"options":{}}`), &query); err != nil || !slices.Equal(query.Values, []float64{0, -.5, 1}) {
		t.Fatalf("numeric coordinates=%v, error=%v", query.Values, err)
	}
}
