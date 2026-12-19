package jsoncodec

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"testing"
)

func TestEncoderKeepsTheProtocolLocalToOneValue(t *testing.T) {
	var output bytes.Buffer
	encoder := jsontext.NewEncoder(&output, jsonv2.OmitZeroStructFields(true), jsontext.CanonicalizeRawFloats(true),
		jsonv2.WithMarshalers(jsonv2.MarshalFunc(func(int) ([]byte, error) { return []byte("99"), nil })))
	wire := struct {
		Start int `json:"start"`
		End   int `json:"end"`
	}{End: 1}
	if err := Encode(encoder, &wire); err != nil {
		t.Fatal(err)
	}
	if err := WriteValue(encoder, json.RawMessage(`1.00e+1000`)); err != nil {
		t.Fatal(err)
	}
	if err := jsonv2.MarshalEncode(encoder, &wire); err != nil {
		t.Fatal(err)
	}
	if got := output.String(); got != "{\"start\":0,\"end\":1}\n1.00e+1000\n{\"end\":99}\n" {
		t.Fatalf("stream changed: %s", got)
	}
}
