package run

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"
)

func TestNewExecutionStateRejectsLossyOrAmbiguousValues(t *testing.T) {
	for _, value := range []any{
		"bad\xfftext",
		json.RawMessage(`{"round":1,"round":2}`),
		json.RawMessage(`{`),
		make(chan int),
	} {
		if state, err := NewExecutionState("strategy.progress", value); !errors.Is(err, ErrInvalidExecutionState) || state.Valid() {
			t.Fatalf("NewExecutionState(%T) = %+v, error = %v", value, state, err)
		}
	}
}

func TestExecutionStateRejectsInvalidEnvelope(t *testing.T) {
	for _, test := range []struct {
		kind    string
		payload Payload
	}{
		{kind: "", payload: controlValue(EncodePayload(struct{}{}))},
		{kind: "interaction"},
	} {
		if _, err := NewExecutionState(test.kind, test.payload); !errors.Is(err, ErrInvalidExecutionState) {
			t.Fatalf("NewExecutionState(%q) error = %v, want ErrInvalidExecutionState", test.kind, err)
		}
	}
}

func FuzzExecutionStateJSONRoundTrip(f *testing.F) {
	f.Add([]byte(`{"kind":"interaction","payload":{"round":2}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		var state ExecutionState
		if err := jsonv2.Unmarshal(data, &state); err != nil {
			return
		}
		encoded, err := jsonv2.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		var decoded ExecutionState
		if err := jsonv2.Unmarshal(encoded, &decoded); err != nil {
			t.Fatal(err)
		}
		if decoded.Kind() != state.Kind() || !decoded.Payload().Equal(state.Payload()) {
			t.Fatalf("round trip = %+v, want %+v", decoded, state)
		}
	})
}

func TestExecutionStateDecodeEnforcesKindAndPayload(t *testing.T) {
	type progress struct {
		Round     int      `json:"round"`
		Remaining []string `json:"remaining"`
	}
	state, err := NewExecutionState("strategy.progress", progress{Round: 2})
	if err != nil {
		t.Fatal(err)
	}
	if got := string(state.Payload().JSON()); got != `{"remaining":[],"round":2}` {
		t.Fatalf("payload = %s", got)
	}
	value, err := state.Decode[progress]("strategy.progress")
	if err != nil || value.Round != 2 || value.Remaining == nil {
		t.Fatalf("decode=%+v error=%v", value, err)
	}
	for _, test := range []struct {
		name, kind, payload string
	}{
		{name: "wrong kind", kind: "another.strategy", payload: `{"round":2}`},
		{name: "unknown member", kind: "strategy.progress", payload: `{"round":2,"extra":true}`},
		{name: "wrong type", kind: "strategy.progress", payload: `{"round":"two"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			state, err := NewExecutionState(test.kind, controlValue(ParsePayload([]byte(test.payload))))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := state.Decode[progress]("strategy.progress"); !errors.Is(err, ErrInvalidExecutionState) {
				t.Fatalf("decode error=%v", err)
			}
		})
	}
	if _, err := (ExecutionState{}).Decode[progress]("strategy.progress"); !errors.Is(err, ErrInvalidExecutionState) {
		t.Fatalf("zero state error=%v", err)
	}
}

func TestExecutionStateWireRejectsUnknownOrMissingMembers(t *testing.T) {
	for _, data := range []string{
		`{"kind":"planning","payload":{},"unknown":true}`,
		`{"kind":"strategy.progress"}`,
	} {
		var state ExecutionState
		if err := jsonv2.Unmarshal([]byte(data), &state); !errors.Is(err, ErrInvalidExecutionState) || state.Valid() {
			t.Fatalf("Unmarshal(%s) error = %v, want ErrInvalidExecutionState", data, err)
		}
	}
}

func TestExecutionStateKeepsCanonicalValueAcrossConstructionAndRestore(t *testing.T) {
	for _, value := range []json.RawMessage{json.RawMessage(`null`), json.RawMessage(`{"z":1.20e-3, "a":"<tag>"}`)} {
		payload := controlValue(ParsePayload(value))
		encoded := controlValue(NewExecutionState("strategy.step", value))
		erased := controlValue(NewExecutionState("strategy.step", payload))
		var restored ExecutionState
		if err := jsonv2.Unmarshal(controlValue(jsonv2.Marshal(encoded)), &restored); err != nil {
			t.Fatal(err)
		}
		for _, state := range []ExecutionState{encoded, erased, restored} {
			decoded, err := state.Decode[Payload]("strategy.step")
			if err != nil || !decoded.Equal(payload) {
				t.Fatalf("state %s decoded to %s, %v, want %s", value, decoded.JSON(), err, payload.JSON())
			}
		}
	}
}
