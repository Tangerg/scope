package protocol

import "encoding/json/jsontext"

func presentJSON(raw []byte) bool {
	value := jsontext.Value(raw)
	return len(value) != 0 && value.Kind() != jsontext.Null.Kind()
}
