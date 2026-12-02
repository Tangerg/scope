package wirejson

import (
	"errors"
	"testing"
)

func TestDecodeReplacesTheDestinationOnlyAfterAdmission(t *testing.T) {
	type record struct {
		ID   string `json:"id"`
		Info string `json:"info"`
	}
	invalid := errors.New("invalid record")
	missingID := errors.New("id required")
	initial := record{ID: "old", Info: "stale"}
	validate := func(candidate *record) error {
		if candidate.ID == "" {
			return missingID
		}
		return nil
	}
	for _, test := range []struct {
		input string
		cause error
	}{
		{`{"id":"new",`, invalid},
		{`{"id":"new","obsolete":true}`, invalid},
		{`{"info":"new"}`, missingID},
	} {
		value := initial
		if err := Decode([]byte(test.input), &value, invalid, "record", validate); !errors.Is(err, test.cause) || value != initial {
			t.Errorf("decode %s = %+v, %v; want unchanged destination and %v", test.input, value, err, test.cause)
		}
	}
	value := initial
	input := []byte(`{"id":"new"}`)
	if err := Decode(input, &value, invalid, "record", validate); err != nil || value != (record{ID: "new"}) {
		t.Errorf("decode %s = %+v, %v; want replacement without omitted fields", input, value, err)
	}
	if err := Decode(input, (*record)(nil), invalid, "record", validate); !errors.Is(err, invalid) {
		t.Errorf("nil destination: %v; want %v", err, invalid)
	}
}
