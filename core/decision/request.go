package decision

import (
	"encoding/json/jsontext"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// Request shares an immutable input and ordered rubric across calls.
// Options belong to the individual call and can be set on a value copy.
// The zero value is invalid.
type Request struct {
	input     jsontext.Value
	questions []wireQuestion
	Options   Options
}

// NewRequest snapshots a JSON string, object, or array and its named questions.
func NewRequest(input jsontext.Value, questions []Question) (Request, error) {
	r := Request{input: input.Clone(), questions: make([]wireQuestion, len(questions))}
	for i, question := range questions {
		r.questions[i] = wireQuestion(question.Clone())
	}
	if err := r.admit(); err != nil {
		return Request{}, fmt.Errorf("decision: create request: %w", err)
	}
	return r, nil
}

// Input returns a detached copy of the JSON supplied to the model.
func (r Request) Input() jsontext.Value { return r.input.Clone() }

func (r Request) QuestionCount() int { return len(r.questions) }

// Question returns a detached question at index i in [0, QuestionCount).
func (r Request) Question(i int) Question { return Question(r.questions[i]).Clone() }

func (r Request) requireQuestions() error {
	if len(r.questions) == 0 {
		return fmt.Errorf("%w: at least one question is required", ErrInvalidRequest)
	}
	return nil
}

// Validate checks the per-call settings and rejects an uninitialized request.
func (r Request) Validate() error {
	if err := r.requireQuestions(); err != nil {
		return err
	}
	if err := r.Options.Validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return nil
}

// Resolve admits r and returns the request a model serves: r with its options
// laid over defaults. A provider maps the result without validating it again.
func (r Request) Resolve(defaults Options) (Request, error) {
	if err := r.Validate(); err != nil {
		return Request{}, err
	}
	options, err := defaults.resolve(r.Options)
	if err != nil {
		return Request{}, err
	}
	r.Options = options
	return r, nil
}

func (r Request) admit() error {
	if err := r.requireQuestions(); err != nil {
		return err
	}
	switch r.input.Kind() {
	case jsontext.KindString, jsontext.KindBeginObject, jsontext.KindBeginArray:
		if !r.input.IsValid() {
			return fmt.Errorf("%w: input must be a valid JSON value", ErrInvalidRequest)
		}
	default:
		return fmt.Errorf("%w: input must be a JSON string, object, or array", ErrInvalidRequest)
	}
	names := make(map[string]struct{}, len(r.questions))
	for i, question := range r.questions {
		if err := Question(question).Validate(); err != nil {
			return fmt.Errorf("questions[%d]: %w", i, err)
		}
		if _, duplicate := names[question.Name]; duplicate {
			return fmt.Errorf("%w: duplicate question name %q", ErrInvalidRequest, question.Name)
		}
		names[question.Name] = struct{}{}
	}
	return nil
}

type wireRequest struct {
	Input     jsontext.Value `json:"input"`
	Questions []wireQuestion `json:"questions"`
	Options   Options        `json:"options,omitzero"`
}

func (r Request) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.requireQuestions(); err != nil {
		return err
	}
	wire := wireRequest{Input: r.input, Questions: r.questions, Options: r.Options}
	if err := jsoncodec.Encode(encoder, &wire); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return nil
}

func (r *Request) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[wireRequest](decoder)
	if err != nil {
		return fmt.Errorf("%w: decode request: %w", ErrInvalidRequest, err)
	}
	candidate := Request{input: wire.Input, questions: wire.Questions, Options: wire.Options}
	if err := candidate.admit(); err != nil {
		return err
	}
	*r = candidate
	return nil
}

func (Request) JSONSchemaModel() any { return wireRequest{} }

func validName(name string) bool {
	return name != "" && utf8.ValidString(name) && strings.TrimSpace(name) == name
}

func exactlyOne(variants ...bool) bool {
	found := false
	for _, present := range variants {
		if present && found {
			return false
		}
		found = found || present
	}
	return found
}
