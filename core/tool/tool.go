package tool

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/samber/lo"

	corejsonschema "github.com/Tangerg/scope/jsonschema"
)

var (
	ErrInvalidTool       = errors.New("tool: invalid tool")
	ErrInvalidInvocation = errors.New("tool: invalid invocation")
)

// Tool is a function that a model can call.
//
// A Tool makes optional declarations, such as [InputValidatingTool], by
// implementing further methods. A Tool that decorates another returns it from
// an Unwrap() Tool method, which lets [As] find the declarations of both. The
// chain of Unwrap calls must end.
type Tool interface {
	Caller
	Definition() Definition
}

// As returns the first Tool in the Unwrap chain of t, starting with t itself,
// that implements T. It does not recover a panic of Unwrap.
func As[T any](t Tool) (T, bool) {
	for t != nil {
		if declared, ok := t.(T); ok {
			return declared, true
		}
		wrapper, ok := t.(interface{ Unwrap() Tool })
		if !ok {
			break
		}
		t = wrapper.Unwrap()
	}
	var zero T
	return zero, false
}

type contractState struct {
	definition Definition
	validate   func([]byte) error
}

func (c *contractState) settle(ctx context.Context, err error) error {
	if c.definition.Effect != EffectSafe || ctx.Err() != nil {
		return err
	}
	if _, definite := ClassifyFailure(err); definite {
		return err
	}
	if _, undecided := errors.AsType[*AuthorizationError](err); undecided {
		return err
	}
	failure, buildErr := NewFailure(FailureConfig{Kind: FailureKindFailed, Cause: err, Output: NewTextOutput(fmt.Sprintf("tool %q failed", c.definition.Name))})
	if buildErr != nil {
		return errors.Join(err, buildErr)
	}
	return failure
}

// Contract validates the calls of a tool without holding the tool. It is
// immutable and safe for concurrent use.
type Contract struct {
	state *contractState
}

// Binding pairs a [Contract] with the tool that executes its calls. It is as
// safe for concurrent use as the tool.
type Binding struct {
	contract   Contract
	executable Caller
}

// Bind reads the definition and the input validator of the tool once. Decorate
// a tool with [Wrap] before binding it.
func Bind(executable Tool) (Binding, error) {
	if lo.IsNil(executable) {
		return Binding{}, fmt.Errorf("%w: tool is nil", ErrInvalidTool)
	}
	definition := executable.Definition()
	if err := definition.Validate(); err != nil {
		return Binding{}, fmt.Errorf("%w: definition: %w", ErrInvalidTool, err)
	}
	validator, err := validatorOf(executable)
	if err != nil {
		return Binding{}, fmt.Errorf("%w: input validation: %w", ErrInvalidTool, err)
	}
	state := &contractState{definition: definition, validate: validator}
	return Binding{contract: Contract{state: state}, executable: executable}, nil
}

func (b Binding) Contract() Contract { return b.contract }

func (b Binding) bound() bool { return b.contract.state != nil }

func (c Contract) Effect() Effect {
	if c.state == nil {
		return EffectUnsafe
	}
	return c.state.definition.Effect
}

func (c Contract) Name() string {
	if c.state == nil {
		return ""
	}
	return c.state.definition.Name
}

func (c Contract) Definition() Definition {
	if c.state == nil {
		return Definition{}
	}
	return c.state.definition
}

// InputValidator returns the validator the tool declared, for a tool that
// delegates to this one. It does not include the schema.
func (c Contract) InputValidator() func([]byte) error {
	if c.state == nil {
		return nil
	}
	return c.state.validate
}

// ValidateResult checks a completed output against the output schema. A request
// for input passes.
func (c Contract) ValidateResult(result Result) error {
	if c.state == nil {
		return fmt.Errorf("%w: contract is zero", ErrInvalidTool)
	}
	if err := result.Validate(); err != nil {
		return fmt.Errorf("tool: result: %w", err)
	}
	if result.InputRequest == nil && c.state.definition.OutputSchema.Valid() {
		if err := c.state.definition.OutputSchema.Validate(result.Output.Details); err != nil {
			return fmt.Errorf("%w: structured output: %w", ErrInvalidResult, err)
		}
	}
	return nil
}

type admittedInput struct {
	contract  *contractState
	arguments string
}

func (a *admittedInput) Arguments() string {
	if a == nil {
		return ""
	}
	return a.arguments
}

func (a *admittedInput) Definition() Definition {
	if a == nil {
		return Definition{}
	}
	return a.contract.definition
}

// Invocation is a call that [Contract.Prepare] admitted.
type Invocation struct {
	*admittedInput
	idempotencyKey IdempotencyKey
	continuation   *Continuation
}

// Prepare admits a request that names the tool and whose arguments, an RFC 7493
// document, satisfy the schema and the input validator. It neither authorizes
// nor runs the call. A Continuation must answer the [InputRequest] of the same
// call.
func (c Contract) Prepare(call Request, admission Admission) (Invocation, error) {
	if c.state == nil {
		return Invocation{}, fmt.Errorf("%w: contract is zero", ErrInvalidInvocation)
	}
	if err := call.Validate(); err != nil {
		return Invocation{}, rejectInput(err.Error(), err)
	}
	if call.Name != c.state.definition.Name {
		return Invocation{}, rejectInput(fmt.Sprintf("call name %q does not match bound tool %q", call.Name, c.state.definition.Name), nil)
	}
	arguments := call.Input()
	if err := c.validateInput([]byte(arguments)); err != nil {
		if rejection, public := ClassifyInputRejection(err); public {
			return Invocation{}, rejection
		}
		return Invocation{}, fmt.Errorf("%w: arguments: %w", ErrInvalidInvocation, err)
	}
	if err := admission.validate(); err != nil {
		return Invocation{}, err
	}
	var continuation *Continuation
	if admission.Continuation != nil {
		continuation = new(*admission.Continuation)
	}
	return Invocation{
		admittedInput:  &admittedInput{contract: c.state, arguments: arguments},
		idempotencyKey: admission.IdempotencyKey,
		continuation:   continuation,
	}, nil
}

func (c Contract) validateInput(arguments []byte) (err error) {
	if schemaErr := c.state.definition.InputSchema.Validate(arguments); schemaErr != nil {
		message := schemaErr.Error()
		if violation, ok := errors.AsType[*corejsonschema.ValidationError](schemaErr); ok {
			message = strings.Join(violation.Reasons(), "; ")
		}
		return rejectInput(message, schemaErr)
	}
	if c.state.validate == nil {
		return nil
	}
	defer func() {
		if recovered := recover(); recovered != nil {
			err = &InputValidationError{cause: &InputValidationPanicError{Value: recovered}}
		}
	}()
	err = c.state.validate(arguments)
	if err == nil {
		return nil
	}
	if rejection, public := ClassifyInputRejection(err); public {
		return rejection
	}
	return &InputValidationError{cause: err}
}

// Call runs an invocation prepared by b's own Contract and rejects any other,
// even one for a tool of the same name.
func (b Binding) Call(ctx context.Context, invocation Invocation) (Result, error) {
	if invocation.admittedInput == nil || invocation.contract != b.contract.state {
		return Result{}, fmt.Errorf("%w: invocation does not belong to binding", ErrInvalidInvocation)
	}
	result, err := b.executable.Call(ctx, invocation)
	if err == nil {
		err = b.contract.ValidateResult(result)
	}
	if err != nil {
		return Result{}, b.contract.state.settle(ctx, err)
	}
	return result, nil
}

func (i Invocation) IdempotencyKey() IdempotencyKey { return i.idempotencyKey }

func (i Invocation) Continuation() (Continuation, bool) {
	if i.continuation == nil {
		return Continuation{}, false
	}
	return *i.continuation, true
}
