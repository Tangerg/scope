package jsonschema

import (
	"errors"
	"hash/maphash"
	"runtime"
	"testing"
	"weak"
)

func TestWireLookupRequiresTheCompleteDocument(t *testing.T) {
	schema := MustParse([]byte(`{"type":"integer","minimum":7}`))
	other := []byte(`{"minimum":8,"type":"integer"}`)
	index := documentIndex{seed: maphash.MakeSeed()}
	index.publish(schema.document)
	if !index.lookup(schema.raw).Equal(schema) {
		t.Fatal("live contract unavailable")
	}
	// Simulate a hash collision without depending on the runtime's hash.
	index.live.Store(maphash.Bytes(index.seed, other), weak.Make(schema.document))
	if index.lookup(other).Valid() {
		t.Fatal("a different minimum selected an unrelated validator")
	}
	runtime.KeepAlive(schema)
}

func TestExternalDocumentIsReleasedAfterPublication(t *testing.T) {
	wire, witness := publishExternalDocument()
	runtime.GC()
	runtime.GC()
	if witness.Value() != nil {
		t.Fatal("the wire index retained an unused contract")
	}
	restored, err := Parse(wire)
	if err != nil || restored.Validate([]byte("7")) != nil || !errors.Is(restored.Validate([]byte("6")), ErrValidation) {
		t.Fatalf("re-reading a released declaration changed its bounds: %v", err)
	}
}

func publishExternalDocument() ([]byte, weak.Pointer[document]) {
	schema := MustParse([]byte(`{"title":"transient external contract","type":"integer","minimum":7}`))
	return schema.JSON(), weak.Make(schema.document)
}
