package run_test

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

type foldedTag string

func (f *foldedTag) UnmarshalText(data []byte) error {
	for i, c := range data {
		if c >= 'A' && c <= 'Z' {
			data[i] = c + ('a' - 'A')
		}
	}
	*f = foldedTag(data)
	return nil
}

func TestExecutionStateOwnsBytesAcrossCustomDecoding(t *testing.T) {
	const original = `{"tag":"ORIGINAL"}`
	payload, err := run.ParsePayload(json.RawMessage(original))
	if err != nil {
		t.Fatal(err)
	}
	state, err := run.NewExecutionState("worker", payload)
	if err != nil {
		t.Fatal(err)
	}
	type header struct {
		Tag foldedTag `json:"tag"`
	}
	value, err := state.Decode[header]("worker")
	if err != nil || value.Tag != "original" {
		t.Fatalf("decode = %+v, %v", value, err)
	}
	if string(state.Payload().JSON()) != original || string(payload.JSON()) != original {
		t.Fatalf("decoder changed committed input: payload %s, state %s", payload.JSON(), state.Payload().JSON())
	}
}

func TestPayloadIsItsOwnEncodedValue(t *testing.T) {
	for _, raw := range []string{`null`, `{"z":3.50e+2,"b":[1,"<"]}`} {
		value, err := run.ParsePayload(json.RawMessage(raw))
		if err != nil {
			t.Fatal(err)
		}
		encoded, err := run.EncodePayload[any](value)
		if err != nil || !encoded.Equal(value) {
			t.Fatalf("encode = %s, %v", encoded.JSON(), err)
		}
		decoded, err := encoded.Decode[run.Payload]()
		if err != nil || !decoded.Equal(value) {
			t.Fatalf("decode = %s, %v", decoded.JSON(), err)
		}
	}
	if encoded, err := run.EncodePayload(run.Payload{}); !errors.Is(err, run.ErrInvalidPayload) || encoded.Valid() {
		t.Fatalf("encoded absent payload: %v", err)
	}
	if decoded, err := (run.Payload{}).Decode[run.Payload](); !errors.Is(err, run.ErrInvalidPayload) || decoded.Valid() {
		t.Fatalf("decoded absent payload: %v", err)
	}
	value, err := run.EncodePayload("input")
	if err != nil {
		t.Fatal(err)
	}
	if decoded, err := value.Decode[any](); err != nil || decoded != "input" {
		t.Fatalf("decode into any = %#v, %v", decoded, err)
	}
}

func TestPayloadDecodesExactDynamicNumbersOrNothing(t *testing.T) {
	type output struct {
		Values []any `json:"values"`
	}
	payload, err := run.ParsePayload([]byte(`{"values":[9007199254740993,1e1000,1.00e+2]}`))
	if err != nil {
		t.Fatal(err)
	}
	value, err := payload.Decode[output]()
	if err != nil || len(value.Values) != 3 || value.Values[0] != json.Number("9007199254740993") || value.Values[1] != json.Number("1e1000") || value.Values[2] != json.Number("1.00e+2") {
		t.Fatalf("values = %v, %v", value, err)
	}
	incomplete, err := run.ParsePayload([]byte(`{"values":[true],"wrong":1}`))
	if err != nil {
		t.Fatal(err)
	}
	if partial, err := incomplete.Decode[output](); !errors.Is(err, run.ErrInvalidPayload) || partial.Values != nil {
		t.Fatalf("returned a partial payload: %+v, %v", partial, err)
	}
}
