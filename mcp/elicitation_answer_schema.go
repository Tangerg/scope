package mcp

import (
	jsonv2 "encoding/json/v2"
	"maps"

	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/mcp/internal/elicitation"
)

const (
	answerActionProperty  = "action"
	answerContentProperty = "content"
)

type elicitationAnswerSchema struct {
	Dialect string                    `json:"$schema"`
	OneOf   []elicitationAnswerBranch `json:"oneOf"`
}

type elicitationAnswerBranch struct {
	Type                 string                      `json:"type"`
	Properties           elicitationAnswerProperties `json:"properties"`
	Required             []string                    `json:"required"`
	AdditionalProperties bool                        `json:"additionalProperties"`
}

type elicitationAnswerProperties struct {
	Action  elicitationActionSchema `json:"action"`
	Content map[string]any          `json:"content,omitzero"`
}

type elicitationActionSchema struct {
	Const string   `json:"const,omitzero"`
	Enum  []string `json:"enum,omitzero"`
}

// The answer uses the form's dialect at its own document root. Content keeps
// the form constraints; only an affirmative answer may carry it.
func elicitationResponseSchema(content map[string]any) (jsonschema.Schema, error) {
	if content["type"] != elicitation.ObjectSchemaType {
		return jsonschema.Schema{}, ErrIncompleteResult
	}
	if dialect, declared := content[string(schemaDialect)]; declared {
		if dialect != elicitation.SchemaDialect {
			return jsonschema.Schema{}, ErrIncompleteResult
		}
		content = maps.Clone(content)
		delete(content, string(schemaDialect))
	}
	if relocatesSchema(content) {
		return jsonschema.Schema{}, ErrIncompleteResult
	}
	schema := elicitationAnswerSchema{Dialect: elicitation.SchemaDialect, OneOf: []elicitationAnswerBranch{
		{
			Type: elicitation.ObjectSchemaType,
			Properties: elicitationAnswerProperties{
				Action:  elicitationActionSchema{Const: elicitation.Accept},
				Content: content,
			},
			Required: []string{answerActionProperty, answerContentProperty},
		},
		{
			Type:       elicitation.ObjectSchemaType,
			Properties: elicitationAnswerProperties{Action: elicitationActionSchema{Enum: []string{elicitation.Decline, elicitation.Cancel}}},
			Required:   []string{answerActionProperty},
		},
	}}
	encoded, err := jsonv2.Marshal(schema)
	if err != nil {
		return jsonschema.Schema{}, err
	}
	return jsonschema.Parse(encoded)
}
