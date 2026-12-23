package jsonschema

import (
	"errors"
	"hash/maphash"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestWireLookupRequiresTheCompleteDocument(t *testing.T) {
	schema := MustParse([]byte(`{"type":"integer","minimum":7}`))
	other := []byte(`{"minimum":8,"type":"integer"}`)
	index := documentIndex{seed: maphash.MakeSeed()}
	index.publish(schema.document)
	if !index.lookup(schema.raw).Equal(schema) {
		t.Fatal("live contract unavailable")
	}
	index.live.Store(maphash.Bytes(index.seed, other), schema.Weak())
	if index.lookup(other).Valid() {
		t.Fatal("a different minimum selected an unrelated validator")
	}
	runtime.KeepAlive(schema)
}

func TestExternalDocumentIsReleasedAfterPublication(t *testing.T) {
	wire, witness := publishExternalDocument()
	runtime.GC()
	runtime.GC()
	if witness.Value().Valid() {
		t.Fatal("the wire index retained an unused contract")
	}
	restored, err := Parse(wire)
	if err != nil || restored.Validate([]byte("7")) != nil || !errors.Is(restored.Validate([]byte("6")), ErrValidation) {
		t.Fatalf("re-reading a released declaration changed its bounds: %v", err)
	}
}

func publishExternalDocument() ([]byte, WeakSchema) {
	schema := MustParse([]byte(`{"title":"transient external contract","type":"integer","minimum":7}`))
	return schema.JSON(), schema.Weak()
}

func TestDelayedCleanupKeepsTheNewerPublication(t *testing.T) {
	index := documentIndex{seed: maphash.MakeSeed()}
	raw := []byte(`{"type":"integer"}`)
	retired := make(chan struct{})
	func() {
		older := &document{raw: raw}
		index.publish(older)
		runtime.AddCleanup(older, func(done chan struct{}) { close(done) }, retired)
	}()
	newer := &document{raw: raw}
	index.publish(newer)
	runtime.GC()
	select {
	case <-retired:
	case <-time.After(5 * time.Second):
		t.Fatal("the older publication was never collected")
	}
	runtime.GC()
	if !index.lookup(raw).Valid() {
		t.Fatal("collecting an older publication evicted the newer one")
	}
	runtime.KeepAlive(newer)
}

func TestSchemaCannotBeComparedByIdentity(t *testing.T) {
	if reflect.TypeFor[Schema]().Comparable() {
		t.Fatal("== would distinguish equal contracts compiled independently")
	}
}
