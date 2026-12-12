package bedrock

import (
	"encoding/json"
	"testing"

	corechat "github.com/Tangerg/scope/core/chat"
)

func TestMapOutputFormat(t *testing.T) {
	format, err := corechat.NewJSONSchemaOutputFormat(corechat.JSONSchemaConfig{
		Name: "answer", Schema: json.RawMessage(`{"type":"object"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, mapErr := mapOutputFormat(&format); mapErr != nil || got == nil || got.TextFormat == nil {
		t.Fatalf("mapOutputFormat(json_schema) = %#v, %v", got, mapErr)
	}
	jsonFormat, err := corechat.NewOutputFormat(corechat.OutputFormatJSON)
	if err != nil {
		t.Fatal(err)
	}
	if got, mapErr := mapOutputFormat(&jsonFormat); mapErr != nil || got != nil {
		t.Fatalf("mapOutputFormat(json) = %#v, %v, want no native schema", got, mapErr)
	}
}
