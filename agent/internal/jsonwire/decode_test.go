package jsonwire

import "testing"

func TestDecodeStrictObject(t *testing.T) {
	type record struct {
		Count int `json:"count" jsonwire:"required"`
	}
	for _, data := range []string{
		``, `{}`, `[1]`, `{"count":null}`, `{"count":1,"extra":2}`,
		`{"count":1,"count":2}`, `{"count":1} {"count":2}`, `null`,
		"{\"count\":\"\xff\"}",
	} {
		if _, err := Decode[record]([]byte(data)); err == nil {
			t.Errorf("accepted invalid required object %q", data)
		}
		if _, err := Decode[*record]([]byte(data)); err == nil {
			t.Errorf("pointer destination accepted invalid required object %q", data)
		}
	}
	got, err := Decode[record]([]byte(`{"count":0}`))
	if err != nil || got.Count != 0 {
		t.Fatalf("explicit zero = %+v, %v", got, err)
	}
	if _, err := Decode[[]int]([]byte(`[1]`)); err != nil {
		t.Fatalf("array without required members rejected: %v", err)
	}
}

func TestDecodeIntoPublishesOnlyCompleteRecords(t *testing.T) {
	type record struct {
		Count int `json:"count" jsonwire:"required"`
	}
	initial := &record{Count: 4}
	current := &initial
	for _, data := range []string{`{}`, `{"count":null}`, `{"count":1,"extra":true}`} {
		if err := DecodeInto([]byte(data), &current); err == nil || current != &initial || initial.Count != 4 {
			t.Fatalf("incomplete record %s changed a previous result: %v", data, err)
		}
	}
	if err := DecodeInto([]byte(`{"count":0}`), &current); err != nil || current == nil || *current == nil || (*current).Count != 0 || initial.Count != 4 {
		t.Fatalf("failed to publish a new explicit zero: %v", err)
	}
}

func TestDecodeRequiresMembersOfEmbeddedStructs(t *testing.T) {
	type inner struct {
		Name string `json:"name" jsonwire:"required"`
	}
	type outer struct {
		inner
		Note string `json:"note,omitempty"`
	}
	if _, err := Decode[outer]([]byte(`{"note":"x"}`)); err == nil {
		t.Fatal("embedded required member was not required")
	}
	if got, err := Decode[outer]([]byte(`{"name":""}`)); err != nil || got.Name != "" {
		t.Fatalf("explicit empty name = %+v, %v", got, err)
	}
}

func TestRequiredMembersAreScopedToThisObject(t *testing.T) {
	type record struct {
		Flag  bool           `json:"flag" jsonwire:"required"`
		Other map[string]int `json:"other"`
		Count int            `json:"count" jsonwire:"required"`
	}
	for _, data := range []string{
		`{"flag":false,"other":{"count":0}}`,
		`{"count":1,"flag":null}`,
		`{"count":1,"flag":false,"fl\u0061g":true}`,
		`{"count":1,"flag":false,"other":{"nested":1,"nested":2}}`,
		`{"count":1,"flag":false,"other":{`,
	} {
		if _, err := Decode[record]([]byte(data)); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
	if _, err := Decode[record]([]byte(`{"count":0,"fl\u0061g":false}`)); err != nil {
		t.Fatal(err)
	}
}
