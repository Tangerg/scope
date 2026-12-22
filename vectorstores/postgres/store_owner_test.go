package postgres

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func TestCoreBytesOwnMetadataAndIdentity(t *testing.T) {
	for name, facts := range map[string]metadata.Map{"null": {}, "empty": metadata.NewMap(), "exact": modeltest.Metadata(t, map[string]json.RawMessage{"value": json.RawMessage(`{"exact":9007199254740993,"scale":1e3,"huge":1e1000000,"nul":"\u0000"}`)})} {
		t.Run(name, func(t *testing.T) {
			encoded, err := jsonv2.Marshal(facts)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := decodeDocument([]byte("native\x00文"), "text", encoded)
			if err != nil || doc.ID != "native\x00文" || !doc.Metadata.Equal(facts) {
				t.Fatalf("native bytes: document=%v error=%v", doc, err)
			}
		})
	}
	for _, facts := range [][]byte{nil, {}, []byte("[]"), []byte("broken")} {
		if _, err := decodeDocument([]byte("one"), "text", facts); err == nil {
			t.Fatalf("malformed Core bytes %q accepted", facts)
		}
	}
}

func TestCoreSelectsAllRowsBeforeEffects(t *testing.T) {
	store := Store{metadataColumn: "facts", fullTable: "documents", width: 2}
	source := func(facts string) *fixtureTransaction {
		return &fixtureTransaction{query: func(string) (pgx.Rows, error) {
			return &fixtureRows{rows: [][]any{{[]byte("one"), "text", []byte(facts)}}}, nil
		}}
	}
	predicate, err := filter.Parse("value[2147483648] is null")
	if err != nil {
		t.Fatal(err)
	}
	ids, err := store.selectRecords(t.Context(), source(`{"value":1}`), predicate)
	if err != nil || len(ids) != 1 || ids[0].ID != "one" {
		t.Fatalf("native int4 restriction leaked into Core: ids=%v error=%v", ids, err)
	}
	predicate, err = filter.Parse("value < 2")
	if err != nil {
		t.Fatal(err)
	}
	if ids, err := store.selectRecords(t.Context(), source(`{"value":"wrong type"}`), predicate); err == nil || ids != nil {
		t.Fatalf("type error concealed: ids=%v error=%v", ids, err)
	}
}
