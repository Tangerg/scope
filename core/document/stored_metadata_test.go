package document_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
)

func TestPhysicalMetadataRestoresTheExactBusinessViewAndOrigin(t *testing.T) {
	origin := document.NewProvenance("notes/guide", []byte("source bytes"))
	origin.Chunks = []document.Chunk{{Parent: "book", Index: 1, Total: 3}, {Parent: "part2", Index: 0, Total: 2}}
	origin.Page = 4
	origin.Bytes = &document.ByteRange{Start: 3, End: 7}
	for _, facts := range []metadata.Map{{}, metadata.NewMap(), modeltest.Metadata(t, map[string]any{"number": json.Number("9007199254740993"), "null": nil})} {
		source := &document.Document{ID: "one", Text: "text", Metadata: facts, Provenance: origin}
		raw, err := source.MarshalStoredMetadata()
		if err != nil {
			t.Fatal(err)
		}
		if facts.Has(document.StoredProvenanceKey) {
			t.Fatal("serialization modified owned metadata")
		}
		copy := &document.Document{ID: "original", Text: "unchanged"}
		if err = copy.UnmarshalStoredMetadata(raw); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(copy.Metadata, facts) || !reflect.DeepEqual(copy.Provenance, origin) || copy.ID != "original" || copy.Text != "unchanged" {
			t.Fatalf("logical projection changed: %#v", copy)
		}
		copy.Provenance.Chunks[0].Parent = "changed"
		if origin.Chunks[0].Parent != "book" {
			t.Fatal("origin aliased source")
		}
		plain := &document.Document{ID: "one", Text: "text", Metadata: facts}
		raw, err = plain.MarshalStoredMetadata()
		if err != nil {
			t.Fatal(err)
		}
		if err = copy.UnmarshalStoredMetadata(raw); err != nil || copy.Provenance != nil || !reflect.DeepEqual(copy.Metadata, facts) {
			t.Fatal("absent origin survived replacing a cell", err)
		}
	}
}

func TestMalformedPhysicalMetadataCannotReplaceTheDocumentOrForgeProvenance(t *testing.T) {
	key := document.StoredProvenanceKey
	original := &document.Document{ID: "doc", Text: "evidence", Metadata: modeltest.Metadata(t, map[string]bool{"visible": true}), Provenance: document.NewProvenance("file", []byte("source"))}
	for _, cell := range []string{"null", "{}", `{"provenance":{} }`, `{"provenance":{"source":"s"}}`, `{"provenance":{"page":2},"unknown":true}`, `{"provenance":{"page":2},"null_metadata":true}`} {
		dst := original.Clone()
		raw := []byte(`{"ordinary":42,"` + key + `":` + cell + `}`)
		if err := dst.UnmarshalStoredMetadata(raw); !errors.Is(err, document.ErrInvalidDocument) || !reflect.DeepEqual(dst, original) {
			t.Fatalf("partial or fabricated origin: %s %#v %v", raw, dst, err)
		}
	}
	for _, raw := range []string{`{"ordinary":42} null`, `{"ordinary":42} garbage`} {
		dst := original.Clone()
		if err := dst.UnmarshalStoredMetadata([]byte(raw)); err == nil || !reflect.DeepEqual(dst, original) {
			t.Fatalf("trailing data changed the stored document: %q, %v", raw, err)
		}
	}
	collision := original.Clone()
	if setErr := collision.Metadata.Set(key, json.RawMessage(`{"provenance":{"page":9}}`)); setErr != nil {
		t.Fatal(setErr)
	}
	if _, err := collision.MarshalStoredMetadata(); !errors.Is(err, document.ErrInvalidDocument) {
		t.Fatalf("reserved user key entered native storage: %v", err)
	}
}
