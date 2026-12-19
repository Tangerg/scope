package chatclient

import (
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"github.com/Tangerg/scope/core/chat"
)

type recipe struct {
	Name  string   `json:"name"`
	Steps []string `json:"steps"`
}

func TestOutputFormatContracts(t *testing.T) {
	text := Text()
	if err := text.validate(); err != nil || text.Contract().Type != chat.OutputFormatText {
		t.Fatalf("Text = (%#v, %v)", text.Contract(), err)
	}
	jsonFormat := JSON[recipe]()
	if err := jsonFormat.validate(); err != nil || jsonFormat.Contract().Type != chat.OutputFormatJSON {
		t.Fatalf("JSON = (%#v, %v)", jsonFormat.Contract(), err)
	}
	schemaFormat, err := JSONSchema[recipe](JSONSchemaConfig{Name: "recipe", Description: "A recipe"})
	if err != nil {
		t.Fatal(err)
	}
	contract := schemaFormat.Contract()
	if contract.Type != chat.OutputFormatJSONSchema || contract.Name != "recipe" || !contract.Schema.Valid() {
		t.Fatalf("JSONSchema contract = %#v", contract)
	}
	contract.Schema.JSON()[0] = '['
	if schemaFormat.Contract().Schema.JSON()[0] != '{' {
		t.Fatal("Contract returned aliased schema bytes")
	}
	if _, err := JSONSchema[recipe](JSONSchemaConfig{}); !errors.Is(err, ErrInvalidOutputFormat) {
		t.Fatalf("invalid JSONSchema error = %v", err)
	}
	if _, err := JSONSchema[chan int](JSONSchemaConfig{Name: "invalid"}); !errors.Is(err, ErrInvalidOutputFormat) {
		t.Fatalf("unsupported JSONSchema type error = %v", err)
	}
	if err := (Format[recipe]{}).validate(); !errors.Is(err, ErrInvalidOutputFormat) {
		t.Fatalf("zero OutputFormat error = %v", err)
	}
}

func TestOutputFormatDecodeStrictJSON(t *testing.T) {
	tests := []struct {
		name string
		raw  string
		want recipe
	}{
		{name: "plain", raw: `{"name":"tea","steps":[]}`, want: recipe{Name: "tea", Steps: []string{}}},
		{name: "complete", raw: `{"name":"tea","steps":["boil","steep"]}`, want: recipe{Name: "tea", Steps: []string{"boil", "steep"}}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := JSON[recipe]().decodeResponse(responseWithText(t, test.raw))
			if err != nil || !reflect.DeepEqual(got, test.want) {
				t.Fatalf("Decode = (%#v, %v), want %#v", got, err, test.want)
			}
		})
	}
}

func TestJSONSchemaOutputEnforcesTheProjectedContract(t *testing.T) {
	type score struct {
		Value int `json:"value" jsonschema:"minimum=1,maximum=3"`
	}
	format, err := JSONSchema[score](JSONSchemaConfig{Name: "score"})
	if err != nil {
		t.Fatal(err)
	}
	contract := format.Contract()
	if err := contract.Schema.UnmarshalJSON([]byte("true")); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{`{"value":0}`, `{"value":4}`, `{}`, `{"value":2,"extra":true}`} {
		if got, err := format.Decode(responseWithText(t, value)); !errors.Is(err, ErrInvalidOutput) || got != (score{}) {
			t.Fatalf("Decode(%s) = %+v, %v; want rejected output", value, got, err)
		}
	}
	if got, err := format.Decode(responseWithText(t, `{"value":2}`)); err != nil || got.Value != 2 {
		t.Fatalf("valid constrained output = %+v, %v", got, err)
	}
}

func TestOutputFormatDecodeRejectsLossyOrAmbiguousJSON(t *testing.T) {
	for _, raw := range []string{
		"```JSON\n{\"name\":\"tea\",\"steps\":[]}\n```",
		`Here: {"name":"tea","steps":[]} done.`,
		`{"name":"tea","steps":[]`,
		`{"name":"first","steps":[]} {"name":"second","steps":[]}`,
		`{"name":"tea","name":"coffee","steps":[]}`,
		string([]byte{'{', '"', 'n', 'a', 'm', 'e', '"', ':', '"', 0xff, '"', ',', '"', 's', 't', 'e', 'p', 's', '"', ':', '[', ']', '}'}),
	} {
		if _, err := JSON[recipe]().decodeText(raw); !errors.Is(err, ErrInvalidOutput) {
			t.Fatalf("Decode(%q) error = %v, want ErrInvalidOutput", raw, err)
		}
	}
}

func TestOutputFormatDecodeBoundaries(t *testing.T) {
	format := JSON[recipe]()
	if _, err := format.decodeResponse(nil); !errors.Is(err, ErrInvalidOutput) {
		t.Fatalf("nil response error = %v", err)
	}
	if got, err := Text().decodeResponse(responseWithText(t, " exact \n")); err != nil || got != " exact \n" {
		t.Fatalf("text Decode = (%q, %v)", got, err)
	}
}

func TestOutputFormatDecodePublic(t *testing.T) {
	format := JSON[recipe]()
	want := recipe{Name: "tea", Steps: []string{"boil", "steep"}}

	got, err := format.Decode(responseWithText(t, `{"name":"tea","steps":["boil","steep"]}`))
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("Decode complete = (%#v, %v), want %#v", got, err, want)
	}

	if _, err := (Format[recipe]{}).Decode(responseWithText(t, `{"name":"tea","steps":[]}`)); !errors.Is(err, ErrInvalidOutputFormat) {
		t.Fatalf("zero format Decode error = %v", err)
	}

	if _, err := format.Decode(nil); !errors.Is(err, ErrInvalidOutput) || !errors.Is(err, chat.ErrInvalidResponse) {
		t.Fatalf("nil response Decode error = %v", err)
	}

	refusal := responseWithParts(t, chat.FinishReasonRefusal, chat.NewRefusalPart(`{"name":"tea","steps":[]}`))
	if _, err := format.Decode(refusal); !errors.Is(err, ErrInvalidOutput) {
		t.Fatalf("refusal Decode error = %v", err)
	}

	truncated := responseWithParts(t, chat.FinishReasonLength, chat.NewTextPart(`{"name":"tea","steps":[]}`))
	var completion *OutputCompletionError
	if _, err := format.Decode(truncated); !errors.As(err, &completion) || completion.FinishReason != chat.FinishReasonLength {
		t.Fatalf("truncated Decode error = %v", err)
	}
}

func responseWithText(t *testing.T, text string) *chat.Response {
	t.Helper()
	return responseWithParts(t, chat.FinishReasonStop, chat.NewTextPart(text))
}

func responseWithParts(t *testing.T, finish chat.FinishReason, parts ...chat.Part) *chat.Response {
	t.Helper()
	message := chat.NewAssistantMessage(parts...)
	response, err := chat.NewResponse(&chat.Output{Message: &message, FinishReason: finish}, &chat.ResponseMetadata{})
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func TestStructuredOutputKeepsDynamicNumbersExact(t *testing.T) {
	type result struct {
		ID any `json:"id"`
	}
	schema, err := JSONSchema[result](JSONSchemaConfig{Name: "result"})
	if err != nil {
		t.Fatal(err)
	}
	response := &chat.Response{Output: &chat.Output{Message: new(chat.NewAssistantMessage(chat.NewTextPart(`{"id":9007199254740993}`))), FinishReason: chat.FinishReasonStop}}
	for _, format := range []Format[result]{JSON[result](), schema} {
		value, err := format.Decode(response)
		if err != nil || value.ID != json.Number("9007199254740993") {
			t.Fatalf("id = %v, %v", value, err)
		}
	}
}
