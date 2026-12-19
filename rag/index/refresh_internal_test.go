package index

import (
	"encoding/json"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
)

func TestContentDigestIsIndependentOfObjectEncoding(t *testing.T) {
	for _, test := range []struct {
		value     any
		reordered json.RawMessage
	}{
		{
			&document.Document{ID: "doc", Text: "hello", Metadata: metadata.NewMap()},
			json.RawMessage(`{ "metadata":{}, "text":"hello", "id":"doc" }`),
		},
		{
			RevisionReceipt{
				Source: "src", Revision: "rev", ProcessingRevision: "split",
				Space: "space", Documents: map[string]string{"doc": "d"},
			},
			json.RawMessage(`{
  "space":"space","source":"src","revision":"rev",
  "processing_revision":"split","documents":{"doc":"d"}
 }`),
		},
	} {
		got, err := contentDigest(test.value)
		if err != nil {
			t.Fatal(err)
		}
		want, err := contentDigest(test.reordered)
		if err != nil || got != want {
			t.Errorf("%T changed identity after field reordering: %s vs %s, %v", test.value, got, want, err)
		}
	}
}
