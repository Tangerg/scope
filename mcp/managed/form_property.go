package managed

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"math/big"
	"slices"
)

type formValueType string

const (
	formString  formValueType = "string"
	formBoolean formValueType = "boolean"
	formInteger formValueType = "integer"
	formNumber  formValueType = "number"
)

func (f formValueType) acceptsDefault(raw json.RawMessage) bool {
	kind := jsontext.Value(raw).Kind()
	switch f {
	case formString:
		return kind == jsontext.KindString
	case formBoolean:
		return kind == jsontext.KindTrue || kind == jsontext.KindFalse
	case formNumber:
		return kind == jsontext.KindNumber
	case formInteger:
		if kind != jsontext.KindNumber {
			return false
		}
		value, ok := new(big.Rat).SetString(string(raw))
		return ok && value.IsInt()
	default:
		return false
	}
}

type formStringFormat string

const (
	formDate     formStringFormat = "date"
	formDateTime formStringFormat = "date-time"
	formEmail    formStringFormat = "email"
	formURI      formStringFormat = "uri"
)

func (f formStringFormat) valid() bool {
	switch f {
	case formDate, formDateTime, formEmail, formURI:
		return true
	default:
		return false
	}
}

// Core already validates JSON Schema values. Keeping length constraints raw
// preserves integral spellings such as 1.0 and 1e2 that Go integers cannot decode.
type formProperty struct {
	Type        formValueType   `json:"type"`
	Title       json.RawMessage `json:"title"`
	Description json.RawMessage `json:"description"`
	Default     json.RawMessage `json:"default"`
	Enum        json.RawMessage `json:"enum"`
	Format      json.RawMessage `json:"format"`
	MinLength   json.RawMessage `json:"minLength"`
	MaxLength   json.RawMessage `json:"maxLength"`
	Minimum     json.RawMessage `json:"minimum"`
	Maximum     json.RawMessage `json:"maximum"`
}

func (f formProperty) validate() error {
	if len(f.Default) != 0 && !f.Type.acceptsDefault(f.Default) {
		return errForm
	}
	if f.Type != formString && (len(f.Enum) != 0 || len(f.Format) != 0 || len(f.MinLength) != 0 || len(f.MaxLength) != 0) {
		return errForm
	}
	switch f.Type {
	case formInteger, formNumber:
		return nil
	case formBoolean, formString:
		if len(f.Minimum) != 0 || len(f.Maximum) != 0 {
			return errForm
		}
	default:
		return errForm
	}
	if len(f.Enum) != 0 {
		var options []*string
		if jsonv2.Unmarshal(f.Enum, &options) != nil || len(options) == 0 || slices.Contains(options, nil) {
			return errForm
		}
	}
	if len(f.Format) != 0 {
		var format formStringFormat
		if jsonv2.Unmarshal(f.Format, &format) != nil || !format.valid() {
			return errForm
		}
	}
	return nil
}
