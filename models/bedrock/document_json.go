package bedrock

import (
	jsonv2 "encoding/json/v2"

	sdkdocument "github.com/aws/aws-sdk-go-v2/service/bedrockruntime/document"
	smithydocument "github.com/aws/smithy-go/document"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Smithy encodes exact numbers only from its own type.
var documentNumbers = jsonv2.WithUnmarshalers(jsoncodec.NumbersAs[smithydocument.Number]())

func documentFromJSON(raw []byte) (sdkdocument.Interface, error) {
	var value any
	if err := jsonv2.Unmarshal(raw, &value, documentNumbers); err != nil {
		return nil, err
	}
	return sdkdocument.NewLazyDocument(value), nil
}
