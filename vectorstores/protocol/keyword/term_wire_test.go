package keyword_test

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/vectorstores/protocol/keyword"
)

// Native indexes persist these terms, so a changed spelling silently stops
// matching every document written before the change.
func TestProjectedTermsKeepTheirPersistedSpelling(t *testing.T) {
	terms, err := keyword.Project(metadata.Map{
		"city":  json.RawMessage(`"Paris"`),
		"tags":  json.RawMessage(`["Paris"]`),
		"year":  json.RawMessage(`2024`),
		"empty": json.RawMessage(`null`),
		"ключ":  json.RawMessage(`"значение/с:разделителем"`),
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"p:0LrQu9GO0Yc",
		"p:Y2l0eQ",
		"p:dGFncw",
		"p:eWVhcg",
		"s:0LrQu9GO0Yc:0LfQvdCw0YfQtdC90LjQtS_RgTrRgNCw0LfQtNC10LvQuNGC0LXQu9C10Lw",
		"s:Y2l0eQ:UGFyaXM",
		"terms",
	}
	if !slices.Equal(terms, want) {
		t.Fatalf("terms = %q\nwant    %q", terms, want)
	}
}
