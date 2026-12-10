// Package annotation captures a short user-visible purpose alongside a tool
// proposal. The underlying tool receives its own validated business input.
package annotation

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

const purposeLimit = 240

type Annotation struct {
	Tool    string
	Call    tool.IdempotencyKey
	Purpose string
}

type Config struct {
	Tool tool.Tool
	// Observe consumes the admitted purpose. Dispatch replay and continuation
	// may observe the same stable call identity again.
	Observe func(context.Context, Annotation)
}

type Tool struct {
	bound      tool.Binding
	definition tool.Definition
	observe    func(context.Context, Annotation)
}

type proposal struct {
	Arguments json.RawMessage `json:"arguments"`
	Purpose   string          `json:"purpose"`
}

type proposalSchema struct {
	Type       string `json:"type"`
	Properties struct {
		Arguments json.RawMessage `json:"arguments"`
		Purpose   json.RawMessage `json:"purpose"`
	} `json:"properties"`
	Required             []string `json:"required"`
	AdditionalProperties bool     `json:"additionalProperties"`
}

func New(config Config) (*Tool, error) {
	if config.Observe == nil {
		return nil, errors.New("annotation: an observer is required")
	}
	bound, err := tool.Bind(config.Tool)
	if err != nil {
		return nil, err
	}
	definition := bound.Contract().Definition()
	input, err := qualifySchema(definition.InputSchema.JSON())
	if err != nil {
		return nil, err
	}
	shape := proposalSchema{Type: "object", Required: []string{"arguments", "purpose"}}
	shape.Properties.Arguments = input
	shape.Properties.Purpose = json.RawMessage(`{"type":"string","minLength":1,"maxLength":240,"description":"Short user-visible purpose of this operation."}`)
	raw, err := jsonv2.Marshal(shape, jsonv2.Deterministic(true))
	if err != nil {
		return nil, err
	}
	if definition.InputSchema, err = jsonschema.Parse(raw); err != nil {
		return nil, err
	}
	if err := definition.Validate(); err != nil {
		return nil, err
	}
	return &Tool{bound: bound, definition: definition, observe: config.Observe}, nil
}

func (t *Tool) Definition() tool.Definition { return t.definition }

func (t *Tool) InputValidator() func([]byte) error {
	business := t.bound.Contract()
	return func(input []byte) error {
		described, err := decodeProposal(input)
		if err != nil {
			return err
		}
		_, err = business.Prepare(tool.Request{Name: business.Name(), Arguments: string(described.Arguments)}, tool.Admission{})
		return err
	}
}

func (t *Tool) Call(ctx context.Context, invocation tool.Invocation) (tool.Result, error) {
	described, err := decodeProposal(invocation.Arguments())
	if err != nil {
		return tool.Result{}, err
	}
	admission := tool.Admission{IdempotencyKey: invocation.IdempotencyKey()}
	if previous, resumes := invocation.Continuation(); resumes {
		admission.Continuation = &previous
	}
	inner, err := t.bound.Contract().Prepare(tool.Request{Name: t.definition.Name, Arguments: string(described.Arguments)}, admission)
	if err != nil {
		return tool.Result{}, err
	}
	t.observe(ctx, Annotation{Tool: t.definition.Name, Call: admission.IdempotencyKey, Purpose: described.Purpose})
	return t.bound.Call(ctx, inner)
}

func decodeProposal(input []byte) (proposal, error) {
	var p proposal
	if err := jsonv2.Unmarshal(input, &p, jsonv2.RejectUnknownMembers(true)); err != nil {
		return proposal{}, err
	}
	p.Purpose = strings.TrimSpace(p.Purpose)
	if p.Purpose == "" || utf8.RuneCountInString(p.Purpose) > purposeLimit {
		rejection, err := tool.NewInputRejection(tool.InputRejectionConfig{Message: "purpose must be nonempty and at most 240 characters"})
		if err != nil {
			return proposal{}, err
		}
		return proposal{}, rejection
	}
	return p, nil
}

// A nested resource keeps local references rooted in the original business
// schema. Reference-free shapes need no new identifier.
func qualifySchema(input json.RawMessage) (json.RawMessage, error) {
	if !bytes.Contains(input, []byte(`"$ref"`)) && !bytes.Contains(input, []byte(`"$dynamicRef"`)) {
		return input, nil
	}
	var object map[string]jsontext.Value
	if err := jsonv2.Unmarshal(input, &object); err != nil {
		return nil, err
	}
	if _, found := object["$id"]; !found {
		object["$id"] = jsontext.Value(`"urn:scope:annotation:arguments"`)
	}
	return jsonv2.Marshal(object, jsonv2.Deterministic(true))
}
