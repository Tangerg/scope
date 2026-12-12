package toolinput

import (
	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/tool"
)

// Binding lets a decorator advertise the same input rules as its delegate.
// The outer contract already validates the projected schema. Creating another
// invocation to rediscover the remaining rules repeats every nested schema.
type Binding struct {
	tool.Binding
	validate func([]byte) error
}

func (b Binding) InputValidator() func([]byte) error { return b.validate }

func Bind(inner tool.Tool) (Binding, error) {
	if lo.IsNil(inner) {
		return Binding{}, tool.ErrInvalidTool
	}
	source := &declaration{Tool: inner}
	bound, err := tool.Bind(source)
	if err != nil {
		return Binding{}, err
	}
	return Binding{Binding: bound, validate: source.validate}, nil
}

// Bind reads InputValidator exactly once and contains declaration panics.
// Capture that read so an outer binding never consults the live tool again.
type declaration struct {
	tool.Tool
	validate func([]byte) error
}

func (d *declaration) InputValidator() func([]byte) error {
	if source, ok := tool.As[tool.InputValidatingTool](d.Tool); ok {
		d.validate = source.InputValidator()
	}
	return d.validate
}
