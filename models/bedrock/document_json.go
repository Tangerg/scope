package bedrock

import (
	jsonv2 "encoding/json/v2"

	"github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	smithydocument "github.com/aws/smithy-go/document"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Smithy's encoder recognizes its own exact number type in dynamic values.
var documentNumbers = jsonv2.WithUnmarshalers(jsoncodec.NumbersAs[smithydocument.Number]())

func documentFromJSON(raw []byte) (document.Interface, error) {
	var value any
	if err := jsonv2.Unmarshal(raw, &value, documentNumbers); err != nil {
		return nil, err
	}
	return document.NewLazyDocument(value), nil
}
