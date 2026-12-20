package jsoncodec

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"
	"testing"
)

func TestStrictValueOwnsItsFieldsInsideAPermissiveStream(t *testing.T) {
	type input struct {
		Count int    `json:"count"`
		Name  string `json:"name"`
	}
	options := jsonv2.JoinOptions(jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true),
		jsonv2.MatchCaseInsensitiveNames(true), jsonv2.StringifyNumbers(true))
	for _, raw := range []string{
		`{"name":"partial","count":2,"count":3}`,
		`{"name":"partial","Count":2}`,
		`{"name":"partial","count":"2"}`,
		"{\"count\":1,\"name\":\"\xff\"}",
	} {
		decoder := jsontext.NewDecoder(strings.NewReader(raw), options)
		if value, err := Decode[input](decoder); err == nil || value != (input{}) {
			t.Errorf("Decode(%q) = %+v, %v", raw, value, err)
		}
	}
	const stream = `{"count":1} {"Count":"2"}`
	decoder := jsontext.NewDecoder(strings.NewReader(stream), options)
	if first, err := Decode[input](decoder); err != nil || first.Count != 1 {
		t.Fatalf("strict record = %+v, %v", first, err)
	}
	var next input
	if err := jsonv2.UnmarshalDecode(decoder, &next); err != nil || next.Count != 2 {
		t.Fatalf("enclosing options lost: %+v, %v", next, err)
	}
	if value, err := Unmarshal[input]([]byte(stream)); err == nil || value != (input{}) {
		t.Fatalf("published the first of two records: %+v, %v", value, err)
	}
}

func TestDynamicNumbersKeepTheirSpellingAtEveryDepth(t *testing.T) {
	type input struct {
		Typed   int              `json:"typed"`
		Dynamic []map[string]any `json:"dynamic"`
	}
	raw := []byte(`{"typed":5,"dynamic":[{"n":1.20e+1000,"id":9007199254740993}]}`)
	value, err := Unmarshal[input](raw)
	if err != nil || value.Typed != 5 || len(value.Dynamic) != 1 ||
		value.Dynamic[0]["n"] != json.Number("1.20e+1000") || value.Dynamic[0]["id"] != json.Number("9007199254740993") {
		t.Fatalf("received %+v, %v", value, err)
	}
}

func TestAdmitWithoutCrossFieldRulesStillRequiresAStrictValue(t *testing.T) {
	type record struct {
		ID int `json:"id"`
	}
	invalid := errors.New("invalid record")
	value := record{ID: 1}
	for _, raw := range []string{`null`, `{"id":2,"extra":0}`, `{"id":2,"id":3}`} {
		err := Admit(jsontext.NewDecoder(strings.NewReader(raw)), &value, invalid, "record", nil)
		if !errors.Is(err, invalid) || value.ID != 1 {
			t.Errorf("decode %s = %+v, %v", raw, value, err)
		}
	}
	if err := Admit(jsontext.NewDecoder(strings.NewReader(`{}`)), &value, invalid, "record", nil); err != nil || value.ID != 0 {
		t.Fatalf("decode empty record = %+v, %v", value, err)
	}
}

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
		{`null`, invalid},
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
