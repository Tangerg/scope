package wirejson

import (
	"encoding/json/jsontext"
	"errors"
	"strings"
	"testing"
)

func TestAdmitReplacesTheDestinationOnlyAfterAdmission(t *testing.T) {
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
		if err := Admit(jsontext.NewDecoder(strings.NewReader(test.input)), &value, invalid, "record", validate); !errors.Is(err, test.cause) || value != initial {
			t.Errorf("decode %s = %+v, %v; want unchanged destination and %v", test.input, value, err, test.cause)
		}
	}
	value := initial
	input := `{"id":"new"}`
	if err := Admit(jsontext.NewDecoder(strings.NewReader(input)), &value, invalid, "record", validate); err != nil || value != (record{ID: "new"}) {
		t.Errorf("decode %s = %+v, %v; want replacement without omitted fields", input, value, err)
	}
}
