package tool_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/scope/core/tool"
)

type validatingTool struct {
	markedTool
	declare func() func([]byte) error
}

func (v validatingTool) InputValidator() func([]byte) error { return v.declare() }

func TestInputAdmissionFreezesDeclarationAndRejectsPanics(t *testing.T) {
	declarations := 0
	cause := errors.New("input is inadmissible")
	executable := validatingTool{declare: func() func([]byte) error {
		declarations++
		return func([]byte) error { return cause }
	}}
	binding, err := tool.Bind(executable)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, err := binding.Contract().Prepare(tool.Request{Name: "marked", Arguments: `{}`}, tool.Admission{})
		defect, found := errors.AsType[*tool.InputValidationError](err)
		if !errors.Is(err, tool.ErrInvalidInvocation) || errors.Is(err, cause) || !found || !errors.Is(defect.Cause(), cause) {
			t.Fatalf("Prepare did not seal the admission diagnostic: %v", err)
		}
	}
	if declarations != 1 {
		t.Fatalf("declarations = %d, want 1", declarations)
	}
	for _, testCase := range []struct {
		name    string
		declare func() func([]byte) error
		bindErr bool
	}{
		{"declaration panic", func() func([]byte) error { panic("declaration failed") }, true},
		{"validation panic", func() func([]byte) error { return func([]byte) error { panic("validation failed") } }, false},
	} {
		t.Run(testCase.name, func(t *testing.T) {
			binding, err := tool.Bind(validatingTool{declare: testCase.declare})
			if testCase.bindErr {
				if !errors.Is(err, tool.ErrInvalidTool) || strings.Contains(err.Error(), "declaration failed") {
					t.Fatalf("Bind = %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err := binding.Contract().Prepare(tool.Request{Name: "marked", Arguments: `{}`}, tool.Admission{}); !errors.Is(err, tool.ErrInvalidInvocation) || strings.Contains(err.Error(), "panicked") {
				t.Fatalf("Prepare = %v", err)
			}
		})
	}
}

func TestInputValidationPanicPreservesDiagnosticCause(t *testing.T) {
	cause := errors.New("validator defect")
	for _, declaration := range []bool{false, true} {
		binding, err := tool.Bind(validatingTool{declare: func() func([]byte) error {
			if declaration {
				panic(cause)
			}
			return func([]byte) error { panic(cause) }
		}})
		if !declaration {
			if err != nil {
				t.Fatal(err)
			}
			_, err = binding.Contract().Prepare(tool.Request{Name: "marked", Arguments: `{}`}, tool.Admission{})
			if !errors.Is(err, tool.ErrInvalidInvocation) {
				t.Fatalf("lost rejection: %v", err)
			}
		}
		defect, found := errors.AsType[*tool.InputValidationError](err)
		if !found {
			t.Fatalf("validator defect missing: %v", err)
		}
		panicErr, ok := errors.AsType[*tool.InputValidationPanicError](defect.Cause())
		if !ok || !errors.Is(panicErr.Unwrap(), cause) || errors.Is(err, cause) || !strings.Contains(panicErr.Error(), cause.Error()) {
			t.Fatalf("lost validator panic: %v", err)
		}
	}
}

type markedTool struct{}

func (markedTool) Definition() tool.Definition {
	return tool.Definition{Name: "marked", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}
}

func (markedTool) Call(context.Context, tool.Invocation) (tool.Result, error) {
	return tool.Result{}, nil
}

// A decorator that reports its inner Tool through Unwrap must not downgrade
// input admission to the schema alone.
func TestBindReadsTheInputValidatorThroughADecorator(t *testing.T) {
	rejection, err := tool.NewInputRejection(tool.InputRejectionConfig{Message: "query is too short"})
	if err != nil {
		t.Fatal(err)
	}
	inner := validatingTool{declare: func() func([]byte) error {
		return func([]byte) error { return rejection }
	}}
	binding, err := tool.Bind(decoratedTool{Tool: inner})
	if err != nil {
		t.Fatal(err)
	}
	_, err = binding.Contract().Prepare(tool.Request{Name: "marked", Arguments: `{}`}, tool.Admission{})
	if public, found := tool.ClassifyInputRejection(err); !found || public.Message() != "query is too short" {
		t.Fatalf("decorated Tool lost its input validator: %v", err)
	}
}

// decoratedTool is a host-written decorator: it adds no behavior and reports
// the Tool it decorates.
type decoratedTool struct{ tool.Tool }

func (d decoratedTool) Unwrap() tool.Tool { return d.Tool }
