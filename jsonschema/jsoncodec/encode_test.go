package jsoncodec

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"testing"
	"time"
)

var enclosing = jsonv2.JoinOptions(json.DefaultOptionsV1(),
	jsonv2.Deterministic(false), jsonv2.StringifyNumbers(true), jsonv2.OmitZeroStructFields(true),
	jsontext.CanonicalizeRawInts(true), jsontext.CanonicalizeRawFloats(true),
	jsonv2.WithMarshalers(jsonv2.MarshalFunc(func(int) ([]byte, error) { return []byte("99"), nil })))

type value[T any] struct{ wire T }

func (v *value[T]) MarshalJSONTo(encoder *jsontext.Encoder) error { return Encode(encoder, &v.wire) }

func newValue[T any](wire T) *value[T] { return &value[T]{wire: wire} }

func TestEnclosingEncoderChangesOnlySpacingAndEscaping(t *testing.T) {
	type octet byte
	for _, test := range []struct {
		value any
		want  string
	}{
		{newValue(5), `5`},
		{newValue(any(5)), `5`},
		{newValue("<a>"), `"\u003ca\u003e"`},
		{newValue([]string(nil)), `[]`},
		{newValue(map[string]int(nil)), `{}`},
		{newValue(map[int]bool{4: true, 3: true, 2: true, 1: true}), `{"1":true,"2":true,"3":true,"4":true}`},
		{newValue([2]byte{}), `"AAA="`},
		{newValue([]octet{1}), `[1]`},
		{newValue(map[string]value[int]{"a": {wire: 1}}), `{"a":1}`},
		{newValue(struct {
			Count int `json:"count,omitempty"`
		}{}), `{"count":0}`},
		{newValue(struct {
			Name string `json:"name,string"`
		}{Name: "a"}), `{"name":"a"}`},
		{newValue(json.RawMessage(`[9007199254740993,1.00e+2]`)), `[9007199254740993,1.00e+2]`},
	} {
		if encoded, err := jsonv2.Marshal(test.value, enclosing); err != nil || string(encoded) != test.want {
			t.Errorf("%T wrote %s, %v; want %s", test.value, encoded, err, test.want)
		}
	}
	for _, refused := range []any{newValue("\xff"), newValue(json.RawMessage(`{"a":1,"a":2}`)), newValue(time.Second)} {
		if encoded, err := jsonv2.Marshal(refused, enclosing); err == nil {
			t.Errorf("%T wrote %s", refused, encoded)
		}
	}
}

func TestEnclosingEncoderKeepsItsOptionsForTheNextValue(t *testing.T) {
	var output bytes.Buffer
	encoder := jsontext.NewEncoder(&output, enclosing)
	if err := Encode(encoder, new(1)); err != nil {
		t.Fatal(err)
	}
	if err := WriteValue(encoder, json.RawMessage(`1.00e+1000`)); err != nil {
		t.Fatal(err)
	}
	if err := jsonv2.MarshalEncode(encoder, 1); err != nil {
		t.Fatal(err)
	}
	if got := output.String(); got != "1\n1.00e+1000\n99\n" {
		t.Fatalf("stream changed: %s", got)
	}
}
