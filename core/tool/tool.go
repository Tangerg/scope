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

// Tool executes invocations admitted by its exact frozen Contract. Errors carry
// no retry, pause, or abort policy; the driving runtime owns those decisions.
//
// A Tool makes optional declarations, such as InputValidatingTool, by
// implementing further methods. A Tool that decorates another reports it
// through an Unwrap() Tool method, so declarations the decorator does not make
// itself remain discoverable through As. Unwrap chains must be finite.
type Tool interface {
	Caller
	// Definition returns a detached, valid schema snapshot. Callers may expose or
	// mutate the returned value without changing subsequent calls or execution.
	Definition() Definition
}

// As returns the first Tool in the Unwrap chain of t, starting with t itself,
// that implements T. Searching from the outside lets a decorator override a
// declaration by implementing it, as an embedding type overrides a promoted
// method. Unwrap and the declarations are Tool code: callers that read them
// own containing their panics.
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

// Compiled schemas own the canonical JSON projected by Definition. Keeping a
// separate mutable definition would let admission and advertised schemas drift.
type contractState struct {
	definition Definition
	validate   func([]byte) error
}

// settle decides what an execution error proves. A safe call changes no state,
// so unless the execution itself was interrupted its error is a complete
// outcome; leaving it unknown would only stall a driver waiting for evidence
// that cannot exist. Cancellation stays unknown so the driver can replay.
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

// Contract is the immutable trust boundary from an untrusted Request to
// an Invocation. It retains the frozen definition, compiled schema, and input
// validator without retaining an executable Tool. It is safe for concurrent use
// independently of the Tool.
type Contract struct {
	state *contractState
}

// Binding associates one immutable Contract with the Tool that executes it.
// Calls may run concurrently when the underlying Tool supports concurrent use.
type Binding struct {
	contract   Contract
	executable Caller
}

// Bind freezes and validates executable. Definition is read exactly once, and
// InputValidatingTool is read through As. Decorate a Tool with Wrap before
// binding it.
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

// Contract returns the exact frozen contract used to prepare this Binding's
// invocations. Retaining it does not retain the executable Tool.
func (b Binding) Contract() Contract { return b.contract }

// bound reports a Binding Bind produced; only Bind sets the contract, and it
// always pairs it with the executable.
func (b Binding) bound() bool { return b.contract.state != nil }

func (c Contract) Effect() Effect {
	if c.state == nil {
		return EffectUnsafe
	}
	return c.state.definition.Effect
}

// Name identifies the frozen execution target without copying its schema.
func (c Contract) Name() string {
	if c.state == nil {
		return ""
	}
	return c.state.definition.Name
}

// Definition returns the frozen definition whose compiled schemas the Contract
// enforces, so the exposed definition and the enforced contract never disagree.
func (c Contract) Definition() Definition {
	if c.state == nil {
		return Definition{}
	}
	return c.state.definition
}

// InputValidator returns the frozen rule beyond the input schema for tools
// that delegate to this Contract. Prepare owns complete input admission.
func (c Contract) InputValidator() func([]byte) error {
	if c.state == nil {
		return nil
	}
	return c.state.validate
}

// ValidateResult applies the same frozen output contract during live execution
// and recovery without retaining an executable Tool. A request for input has no
// completed output yet; failed-call diagnostics are not successful Results.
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

// One allocation identifies a single admission, even if another invocation
// has exactly the same arguments and contract. Policy can inspect this input
// without acquiring the call's identity key or continuation.
type admittedInput struct {
	contract  *contractState
	arguments string
}

// Arguments returns the exact JSON object admitted by the contract.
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

// Invocation is a complete JSON object admitted by one exact frozen Tool
// contract. Its fields are intentionally private: only Contract.Prepare can
// promote an untrusted model proposal into an executable invocation.
type Invocation struct {
	*admittedInput
	idempotencyKey IdempotencyKey
	continuation   *Continuation
}

// Prepare validates identity, RFC 7493 JSON syntax, the frozen input schema,
// and its independent input validator. It does not invoke the executable Tool
// or authorization policy. The invocation's arguments are the Request's Input.
// A driving runtime may supply a Continuation only for the same call that
// produced its committed InputRequest.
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

// Call executes an Invocation prepared by this Binding's exact Contract. It
// rejects another binding's contract even when the public Tool name matches.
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
