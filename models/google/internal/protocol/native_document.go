package protocol

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/metadata"
)

const (
	inlineDataHolder = "inlineData"
	inlineDataMember = "data"
)

// PreserveNativeResponse states the native document [GenerationClient] decoded
// under key: the facts Core does not model, each of them once.
func PreserveNativeResponse(extra *metadata.Map, key string, response *genai.GenerateContentResponse) error {
	if response.SDKHTTPResponse == nil {
		return errors.New("google: response has no native document")
	}
	if err := extra.Set(key, jsontext.Value(response.SDKHTTPResponse.Body)); err != nil {
		return fmt.Errorf("google: preserve native response: %w", err)
	}
	return nil
}

// WithoutInlineData copies a native document without the payloads its holders,
// the members carrying inline media, enclose. Core outputs already carry those
// bytes, so what remains is every native fact Core does not model.
func WithoutInlineData(document []byte, holders ...string) (jsontext.Value, error) {
	if !slices.ContainsFunc(holders, func(holder string) bool {
		return bytes.Contains(document, []byte(`"`+holder+`"`))
	}) {
		return document, nil
	}
	var native bytes.Buffer
	copier := nativeDocumentCopier{
		source: jsontext.NewDecoder(bytes.NewBuffer(document)), target: jsontext.NewEncoder(&native), holders: holders,
	}
	if err := copier.copyValue(false); err != nil {
		return nil, err
	}
	return native.Bytes(), nil
}

type nativeDocumentCopier struct {
	source  *jsontext.Decoder
	target  *jsontext.Encoder
	holders []string
}

func (n *nativeDocumentCopier) copyValue(held bool) error {
	switch n.source.PeekKind() {
	case jsontext.KindBeginObject:
		if err := n.copyToken(); err != nil {
			return err
		}
		for n.source.PeekKind() != jsontext.KindEndObject {
			token, err := n.source.ReadToken()
			if err != nil {
				return err
			}
			name := token.String()
			if held && name == inlineDataMember {
				if err := n.source.SkipValue(); err != nil {
					return err
				}
				continue
			}
			if err := n.target.WriteToken(jsontext.String(name)); err != nil {
				return err
			}
			if err := n.copyValue(slices.Contains(n.holders, name)); err != nil {
				return err
			}
		}
		return n.copyToken()
	case jsontext.KindBeginArray:
		if err := n.copyToken(); err != nil {
			return err
		}
		for n.source.PeekKind() != jsontext.KindEndArray {
			if err := n.copyValue(held); err != nil {
				return err
			}
		}
		return n.copyToken()
	default:
		value, err := n.source.ReadValue()
		if err != nil {
			return err
		}
		return n.target.WriteValue(value)
	}
}

func (n *nativeDocumentCopier) copyToken() error {
	token, err := n.source.ReadToken()
	if err != nil {
		return err
	}
	return n.target.WriteToken(token)
}
