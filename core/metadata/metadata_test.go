package metadata_test

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"testing"

	"github.com/Tangerg/scope/core/metadata"
)

func TestSetRejectsInvalidInputs(t *testing.T) {
	tests := []struct {
		name  string
		m     metadata.Map
		key   string
		value any
		want  error
	}{
		{name: "empty key", m: metadata.Map{}, value: 1, want: metadata.ErrEmptyKey},
		{name: "unsupported value", m: metadata.Map{}, key: "key", value: func() {}, want: nil},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.m.Set(tt.key, tt.value)
			if err == nil {
				t.Fatal("Set returned nil error")
			}
			if tt.want != nil && !errors.Is(err, tt.want) {
				t.Fatalf("Set error = %v, want errors.Is(%v)", err, tt.want)
			}
		})
	}

	t.Run("nil map initializes in place", func(t *testing.T) {
		var m metadata.Map
		if err := m.Set("key", 1); err != nil {
			t.Fatalf("Set on nil map: %v", err)
		}
		value, ok, err := m.Decode[int]("key")
		if err != nil || !ok || value != 1 {
			t.Fatalf("Decode after lazy init = (%v, %v, %v), want (1, true, nil)", value, ok, err)
		}
	})

	t.Run("nil pointer receiver", func(t *testing.T) {
		var m *metadata.Map
		if err := m.Set("key", 1); !errors.Is(err, metadata.ErrNilMap) {
			t.Fatalf("Set on nil *Map = %v, want ErrNilMap", err)
		}
	})
}

func TestMergeAndCloneShareNoWritableState(t *testing.T) {
	source, err := metadata.FromValues(map[string]any{"shared": map[string]string{"from": "source"}, "added": true})
	if err != nil {
		t.Fatal(err)
	}
	var empty metadata.Map
	empty.Merge(metadata.Map{})
	if !empty.IsZero() {
		t.Fatal("merge initialized absent target")
	}
	empty.Merge(source)
	target, err := metadata.FromValues(map[string]any{"shared": "target", "original": 1})
	if err != nil {
		t.Fatal(err)
	}
	target.Merge(source)
	clone := target.Clone()
	if !clone.Equal(target) {
		t.Fatal("same entries compared unequal")
	}
	if !target.Has("original") || target.Len() != 3 || empty.Len() != 2 {
		t.Fatal("merge lost or added keys")
	}
	if err := source.Set("shared", "later"); err != nil {
		t.Fatal(err)
	}
	target.Delete("added")
	if target.Equal(clone) || !clone.Has("added") || !empty.Has("added") || !source.Has("added") {
		t.Fatal("delete escaped its target")
	}
	for _, fields := range []metadata.Map{empty, target, clone} {
		if got := string(fields.Raw("shared")); got != `{"from":"source"}` {
			t.Fatalf("merge aliased source: %s", got)
		}
	}
}

func TestDecodeMissingAndTypeMismatch(t *testing.T) {
	if got, ok, err := (metadata.Map{}).Decode[string]("missing"); err != nil || ok || got != "" {
		t.Fatalf("missing Decode = (%q, %v, %v)", got, ok, err)
	}

	m := metadata.Map{}
	if err := m.Set("count", 3); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := m.Decode[string]("count"); err == nil || !ok {
		t.Fatalf("type mismatch Decode = (present %v, error %v)", ok, err)
	}
}

func mapOf(t *testing.T, fields map[string]any) metadata.Map {
	t.Helper()
	encoded, err := jsonv2.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	var values metadata.Map
	if err := jsonv2.Unmarshal(encoded, &values); err != nil {
		t.Fatal(err)
	}
	return values
}

func TestSetCoreFieldsSkipsUnsetOptions(t *testing.T) {
	native := mapOf(t, map[string]any{"steps": 4})
	if err := native.SetCoreFields(
		metadata.CoreField{Name: "prompt", Value: "draw"},
		metadata.CoreField{Name: "format", Value: ""},
		metadata.CoreField{Name: "seed", Value: new(int64(0))},
		metadata.CoreField{Name: "width", Value: (*int64)(nil)},
		metadata.CoreField{Name: "voice"},
	); err != nil {
		t.Fatal(err)
	}
	if want := mapOf(t, map[string]any{"steps": 4, "prompt": "draw", "seed": 0}); !native.Equal(want) {
		t.Fatalf("native object = %v; want %v", native, want)
	}
}

func TestSetCoreFieldsRefusesACompetingMemberWithoutWriting(t *testing.T) {
	native := mapOf(t, map[string]any{"seed": nil})
	err := native.SetCoreFields(
		metadata.CoreField{Name: "prompt", Value: "draw"},
		metadata.CoreField{Name: "seed"},
	)
	if !errors.Is(err, metadata.ErrCoreOwnedField) || native.Has("prompt") {
		t.Fatalf("SetCoreFields() = %v, native object %v", err, native)
	}
	if err := (*metadata.Map)(nil).SetCoreFields(); !errors.Is(err, metadata.ErrNilMap) {
		t.Fatalf("nil map: SetCoreFields() = %v", err)
	}
}

func TestSetRejectsMalformedRawValuesBeforePublication(t *testing.T) {
	var fields metadata.Map
	for _, raw := range []string{"", "{", "invalid", "1e+", "01", "1/2", "0x1", "null true"} {
		if err := fields.Set("value", json.RawMessage(raw)); !errors.Is(err, metadata.ErrInvalidValue) || !fields.IsZero() {
			t.Errorf("Set(%q) left %s, err=%v", raw, fields.Raw("value"), err)
		}
	}
}

func TestJSONRoundTrip(t *testing.T) {
	var src metadata.Map
	if err := src.Set("name", "scope"); err != nil {
		t.Fatal(err)
	}
	if err := src.Set("nested", map[string]any{"enabled": true}); err != nil {
		t.Fatal(err)
	}

	encoded, err := jsonv2.Marshal(src)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var got metadata.Map
	if err := jsonv2.Unmarshal(encoded, &got); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if !reflect.DeepEqual(got, src) {
		t.Fatalf("round trip = %#v, want %#v", got, src)
	}
}

type rewritingDecoder struct{}

func (*rewritingDecoder) UnmarshalJSON(data []byte) error {
	data[0] = '['
	return nil
}

func TestMapOwnsPublishedBytes(t *testing.T) {
	raw := json.RawMessage(`{"n":1}`)
	src, err := metadata.FromValues(map[string]json.RawMessage{"value": raw})
	if err != nil {
		t.Fatal(err)
	}
	raw[0] = '['
	clone := src.Clone()
	clone.Raw("value")[0] = '['
	src.RawValues()["value"].(json.RawMessage)[0] = '['
	if _, ok, decodeErr := src.Decode[rewritingDecoder]("value"); decodeErr != nil || !ok {
		t.Fatalf("custom decode: %t, %v", ok, decodeErr)
	}
	rewrite := jsonv2.MarshalFunc(func(entry json.RawMessage) ([]byte, error) {
		clear(entry)
		return []byte("null"), nil
	})
	if encoded, encodeErr := jsonv2.Marshal(src, jsonv2.WithMarshalers(rewrite)); encodeErr != nil || string(encoded) != `{"value":{"n":1}}` {
		t.Fatalf("custom encoder reached stored bytes: %s, %v", encoded, encodeErr)
	}
	tree, err := src.Value("value")
	if err != nil {
		t.Fatal(err)
	}
	tree.(map[string]any)["n"] = false
	for _, m := range []metadata.Map{clone, src} {
		if got := string(m.Raw("value")); got != `{"n":1}` {
			t.Fatalf("published metadata changed to %s", got)
		}
	}
	if !(metadata.Map{}).Clone().IsZero() {
		t.Fatal("clone lost null presence")
	}
}

func TestValueMapBoundary(t *testing.T) {
	source := map[string]any{
		"name":  "scope",
		"count": json.Number("2"),
		"large": json.Number("9007199254740993"),
		"nested": map[string]any{
			"values": []any{json.Number("9007199254740993"), json.Number("0.25")},
			"ok":     true,
		},
	}
	encoded, err := metadata.FromValues(source)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := encoded.Values()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(decoded, source) {
		t.Fatalf("Values = %#v, want %#v", decoded, source)
	}
	if _, err := metadata.FromValues(map[string]any{"bad": func() {}}); err == nil {
		t.Fatal("FromValues accepted runtime behavior")
	}
}

func TestValuesPreservesJSONNumbers(t *testing.T) {
	for _, text := range []string{"9007199254740993", "9007199254740993.0", "9.007199254740993e15", "1e1000", "0.1"} {
		t.Run(text, func(t *testing.T) {
			encoded, err := metadata.FromValues(map[string]json.RawMessage{"number": json.RawMessage(text), "nested": json.RawMessage(`{"values":[` + text + `]}`)})
			if err != nil {
				t.Fatal(err)
			}
			values, err := encoded.Values()
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]any{
				"number": json.Number(text),
				"nested": map[string]any{"values": []any{json.Number(text)}},
			}
			if !reflect.DeepEqual(values, want) {
				t.Fatalf("Values = %#v, want %#v", values, want)
			}
			roundTrip, err := metadata.FromValues(values)
			if err != nil || !roundTrip.Equal(encoded) {
				t.Fatalf("round trip = %v, %v", roundTrip, err)
			}
		})
	}
}

func TestSetPreservesMalformedJSONCause(t *testing.T) {
	var m metadata.Map
	err := m.Set("facts", json.RawMessage(`{"tags":{"id":1,"id":2}}`))
	syntax, ok := errors.AsType[*jsontext.SyntacticError](err)
	if !m.IsZero() || !errors.Is(err, metadata.ErrInvalidValue) || !errors.Is(err, jsontext.ErrDuplicateName) || !ok || syntax.JSONPointer != "/tags/id" {
		t.Fatalf("malformed metadata: %v, %v", m, err)
	}
}

func TestMetadataRejectsLossyJSONAtomically(t *testing.T) {
	invalid := string([]byte{0xff})
	value, err := metadata.FromValues(map[string]bool{"retained": true})
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		key   string
		value any
	}{{invalid, "value"}, {"value", invalid}, {"value", json.RawMessage(`{"key":1,"key":2}`)}} {
		if err := value.Set(test.key, test.value); err == nil {
			t.Fatal("metadata admitted lossy JSON")
		}
		if value.Len() != 1 || string(value.Raw("retained")) != "true" {
			t.Fatal("rejection mutated metadata")
		}
	}
	for _, raw := range [][]byte{[]byte(`[]`), []byte(`{"value":{"key":1,"key":2}}`), []byte(`{"":1}`), {'{', '"', 0xff, '"', ':', '1', '}'}} {
		if err := jsonv2.Unmarshal(raw, &value); err == nil {
			t.Fatal("metadata parsed lossy JSON")
		}
		if value.Len() != 1 || string(value.Raw("retained")) != "true" {
			t.Fatal("failed parsing mutated metadata")
		}
	}
}

func TestMetadataPreservesAbsentAndExplicitlyEmptyValues(t *testing.T) {
	if metadata.NewMap().Equal(metadata.Map{}) {
		t.Fatal("null and {} compared equal")
	}
	for _, test := range []struct {
		value metadata.Map
		json  string
	}{{metadata.Map{}, "null"}, {metadata.NewMap(), "{}"}} {
		encoded, err := jsonv2.Marshal(test.value)
		if err != nil || string(encoded) != test.json {
			t.Fatalf("metadata = %s, %v; want %s", encoded, err, test.json)
		}
		var decoded metadata.Map
		if decodeErr := jsonv2.Unmarshal(encoded, &decoded); decodeErr != nil {
			t.Fatal(decodeErr)
		}
		if test.value.IsZero() != decoded.IsZero() || decoded.Len() != 0 {
			t.Fatalf("metadata presence changed during round trip: %#v", decoded)
		}
	}
}

func TestTypedProjectionPreservesDynamicNumbersAndIgnoresUnselectedFields(t *testing.T) {
	var facts metadata.Map
	if err := facts.Set("result", json.RawMessage(`{"id":9007199254740993,"other":true}`)); err != nil {
		t.Fatal(err)
	}
	type projection struct {
		ID any `json:"id"`
	}
	value, found, err := facts.Decode[projection]("result")
	if err != nil || !found || value.ID != json.Number("9007199254740993") {
		t.Fatalf("selected id = %v, %v, %v", value, found, err)
	}
}
