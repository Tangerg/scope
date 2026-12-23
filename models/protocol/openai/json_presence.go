package openai

import (
	"encoding/json/jsontext"

	"github.com/openai/openai-go/v4/packages/respjson"
)

// respjson.Field.Valid is false for a value of an unexpected type.
func present(field respjson.Field) bool {
	raw := field.Raw()
	return raw != respjson.Omitted && raw != respjson.Null
}

func presentJSON(raw []byte) bool {
	value := jsontext.Value(raw)
	return len(value) != 0 && value.Kind() != jsontext.Null.Kind()
}

func falseJSON(raw []byte) bool {
	return jsontext.Value(raw).Kind() == jsontext.False.Kind()
}
