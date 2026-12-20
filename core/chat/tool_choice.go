package chat

import (
	"errors"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/jsonschema"
)

var ErrInvalidToolChoice = errors.New("chat: invalid tool choice")

type ToolChoiceMode string

const (
	ToolChoiceAuto     ToolChoiceMode = "auto"
	ToolChoiceNone     ToolChoiceMode = "none"
	ToolChoiceRequired ToolChoiceMode = "required"
	ToolChoiceNamed    ToolChoiceMode = "named"
)

var choiceModes = ToolChoice{}.JSONSchemaConstraints().Union

func (ToolChoiceMode) JSONSchemaEnum() []string { return choiceModes.Values() }

func (t ToolChoiceMode) Valid() bool { return slices.Contains(t.JSONSchemaEnum(), string(t)) }

// ToolParallelism states whether one response may request multiple calls; the
// zero value delegates the decision to the provider.
type ToolParallelism string

const (
	ToolParallelismAllow  ToolParallelism = "allow"
	ToolParallelismSingle ToolParallelism = "single"
)

func (ToolParallelism) JSONSchemaEnum() []string {
	return []string{"", string(ToolParallelismAllow), string(ToolParallelismSingle)}
}

func (t ToolParallelism) Valid() bool { return slices.Contains(t.JSONSchemaEnum(), string(t)) }

type ToolChoice struct {
	Mode        ToolChoiceMode  `json:"mode"`
	Name        string          `json:"name,omitempty" jsonschema:"minLength=1"`
	Parallelism ToolParallelism `json:"parallelism,omitempty"`
}

func (t *ToolChoice) Clone() *ToolChoice {
	if t == nil {
		return nil
	}
	clone := *t
	return &clone
}

func (ToolChoice) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Union: &jsonschema.TaggedUnion{Discriminator: "mode", Variants: []jsonschema.Variant{
		{Value: string(ToolChoiceAuto), Optional: []string{"parallelism"}},
		{Value: string(ToolChoiceNone)},
		{Value: string(ToolChoiceRequired), Optional: []string{"parallelism"}},
		{Value: string(ToolChoiceNamed), Required: []string{"name"}, Optional: []string{"parallelism"}},
	}}}
}

func (t ToolChoice) Validate() error {
	if !t.Parallelism.Valid() {
		return fmt.Errorf("%w: unknown parallelism %q", ErrInvalidToolChoice, t.Parallelism)
	}
	fields := make([]string, 0, 2)
	if t.Name != "" {
		fields = append(fields, "name")
	}
	if t.Parallelism != "" {
		fields = append(fields, "parallelism")
	}

	if !choiceModes.Matches(string(t.Mode), fields...) {
		return fmt.Errorf("%w: name or parallelism does not match mode %q", ErrInvalidToolChoice, t.Mode)
	}
	if t.Mode == ToolChoiceNamed && !toolNamePattern.MatchString(t.Name) {
		return fmt.Errorf("%w: name must match %s", ErrInvalidToolChoice, toolNamePattern)
	}
	return nil
}

func (t *ToolChoice) validateFor(eager toolNames) error {
	if t == nil {
		return nil
	}
	if len(eager) == 0 {
		return fmt.Errorf("%w: tool_choice requires at least one tool", ErrInvalidRequest)
	}
	if err := t.Validate(); err != nil {
		return fmt.Errorf("%w: tool_choice: %w", ErrInvalidRequest, err)
	}
	if _, exists := eager[t.Name]; t.Mode == ToolChoiceNamed && !exists {
		return fmt.Errorf("%w: tool_choice names undefined tool %q", ErrInvalidRequest, t.Name)
	}
	return nil
}
