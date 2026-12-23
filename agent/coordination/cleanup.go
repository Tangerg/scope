package coordination

import (
	"context"
	"fmt"
	"time"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

const (
	cleanupStateKind = "coordination.cleanup"
	bodyKey          = "body"
	cleanupKey       = "cleanup"
)

var (
	failureBodyEnded    = run.NewFailureClassification(run.FailureKindExecution, "coordination.cleanup.body.ended")
	failureCleanupEnded = run.NewFailureClassification(run.FailureKindExecution, "coordination.cleanup.ended")
)

// CleanupInput tells a cleanup Program what the body was given and how it ended.
type CleanupInput[I any] struct {
	Input       I               `json:"input"`
	Termination run.Termination `json:"termination"`
}

type CleanupConfig struct {
	Name        string
	Description string
	// Body declares the ports of the compiled Program.
	Body run.ChildBinding
	// Cleanup takes a [CleanupInput]. Its output is discarded.
	Cleanup run.ChildBinding
	// Grace is the [run.BindingConfig] TerminationGrace of the compiled Program.
	// It covers both the end of a canceled body and its cleanup.
	Grace time.Duration
}

// CompileCleanup returns the Program that runs Body and then Cleanup however
// Body ended, including by the cancellation or deadline of the Program itself,
// which first cancels Body. Only a kill, an elapsed Grace, or a Body that never
// started skips Cleanup.
//
// The Program ends as Body did. A failed cleanup replaces a completed or
// canceled Body, and never the failure of Body itself.
func CompileCleanup[I, O any](build run.Build, config CleanupConfig) (run.Program[I, O], error) {
	var zero run.Program[I, O]
	if !config.Body.Valid() || !config.Cleanup.Valid() || config.Grace <= 0 {
		return zero, fmt.Errorf("%w: Body, Cleanup and a positive Grace are required", ErrInvalidConfig)
	}
	accepted, err := jsonschema.For[CleanupInput[I]]()
	if err != nil {
		return zero, err
	}
	if !accepted.Equal(config.Cleanup.Program.Descriptor().InputSchema()) {
		return zero, fmt.Errorf("%w: Cleanup must take a %T", ErrInvalidConfig, CleanupInput[I]{})
	}
	body := config.Body.Program.Descriptor()
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{
		Name: config.Name, Description: config.Description, InputSchema: body.InputSchema(), OutputSchema: body.OutputSchema(),
	})
	if err != nil {
		return zero, err
	}
	return build.Bind[I, O](run.BindingConfig{
		Definition:       &cleanupDefinition{descriptor: descriptor, body: config.Body, cleanup: config.Cleanup},
		Children:         []run.Program[run.Payload, run.Payload]{config.Body.Program, config.Cleanup.Program},
		Configuration:    struct{ Body, Cleanup *run.ChildBinding }{&config.Body, &config.Cleanup},
		TerminationGrace: config.Grace,
	})
}

type cleanupDefinition struct {
	descriptor run.Descriptor
	body       run.ChildBinding
	cleanup    run.ChildBinding
}

func (c *cleanupDefinition) Descriptor() run.Descriptor { return c.descriptor }

func (c *cleanupDefinition) Start(input run.Payload) (run.Execution, error) {
	return &cleanupExecution{definition: c, input: input}, nil
}

func (c *cleanupDefinition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	state, err := restore.Decode(ctx, point.State, cleanupStateKind, ErrInvalidExecutionState, func(_ context.Context, state *cleanupState) error {
		return state.restore(point)
	})
	if err != nil {
		return nil, err
	}
	return &cleanupExecution{definition: c, input: point.Input, state: state}, nil
}

type cleanupState struct {
	Body     child.Invocation  `json:"body"`
	Cleanup  *child.Invocation `json:"cleanup,omitzero"`
	Canceled bool              `json:"canceled,omitzero"`
}

func (c *cleanupState) restore(point run.RestorePoint) error {
	if !c.Canceled {
		if err := awaited.None(point, ErrInvalidExecutionState); err != nil {
			return err
		}
	}
	current, name := &c.Body, bodyKey
	if c.Cleanup != nil {
		if !c.Body.Termination().Valid() {
			return ErrInvalidExecutionState
		}
		current, name = c.Cleanup, cleanupKey
	}
	key, err := run.ParseChildKey(name)
	if err != nil {
		return err
	}
	if current.Done() {
		return ErrInvalidExecutionState
	}
	if err := current.Bind(point.Process(), key); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
	}
	return nil
}

type cleanupExecution struct {
	definition *cleanupDefinition
	input      run.Payload
	state      cleanupState
}

func (c *cleanupExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(cleanupStateKind, c.state)
}

func (c *cleanupExecution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if turn.Step == 1 {
		return c.start(turn, c.definition.body, bodyKey, c.input, &c.state.Body)
	}
	for _, message := range turn.Messages.All {
		if _, ok := message.(run.Completion); ok && c.state.Canceled {
			continue
		}
		if !c.accept(message) {
			return run.Transition{}, ErrInvalidProtocol
		}
	}
	switch {
	case c.state.Cleanup != nil && c.state.Cleanup.Done():
		return c.conclude(turn)
	case c.state.Cleanup != nil:
		return run.Yield(turn.Messages.Len(), nil)
	case c.state.Body.Rejection().Valid():
		return run.Fail(turn.Messages.Len(), c.state.Body.Rejection())
	case c.state.Body.Done():
		return c.startCleanup(turn)
	case turn.RequestedTermination.Valid() && !c.state.Canceled:
		return c.cancelBody(turn)
	default:
		return run.Yield(turn.Messages.Len(), nil)
	}
}

func (c *cleanupExecution) accept(message run.Message) bool {
	if c.state.Cleanup != nil {
		return c.state.Cleanup.Accept(message)
	}
	return c.state.Body.Accept(message)
}

func (c *cleanupExecution) start(turn run.Turn, binding run.ChildBinding, name string, input run.Payload, invocation *child.Invocation) (run.Transition, error) {
	key, err := run.ParseChildKey(name)
	if err != nil {
		return run.Transition{}, err
	}
	spec, err := binding.Spec(key, input)
	if err != nil {
		return run.Transition{}, err
	}
	started, effect, err := child.Start(turn.Process, spec)
	if err != nil {
		return run.Transition{}, err
	}
	*invocation = started
	return run.Yield(turn.Messages.Len(), []run.Effect{effect})
}

func (c *cleanupExecution) cancelBody(turn run.Turn) (run.Transition, error) {
	effect, err := run.NewChildCancelEffect(c.state.Body.Process(), turn.RequestedTermination.Reason())
	if err != nil {
		return run.Transition{}, err
	}
	c.state.Canceled = true
	return run.Yield(turn.Messages.Len(), []run.Effect{effect})
}

func (c *cleanupExecution) startCleanup(turn run.Turn) (run.Transition, error) {
	input, err := run.EncodePayload(CleanupInput[run.Payload]{Input: c.input, Termination: c.state.Body.Termination()})
	if err != nil {
		return run.Transition{}, err
	}
	c.state.Cleanup = new(child.Invocation)
	return c.start(turn, c.definition.cleanup, cleanupKey, input, c.state.Cleanup)
}

func (c *cleanupExecution) conclude(turn run.Turn) (run.Transition, error) {
	consumed := turn.Messages.Len()
	if failure, failed := c.state.Body.Termination().Failure(); failed {
		return run.Fail(consumed, failure)
	}
	if _, failure := c.state.Cleanup.Outcome(failureCleanupEnded, "cleanup"); failure.Valid() {
		return run.Fail(consumed, failure)
	}
	output, failure := c.state.Body.Outcome(failureBodyEnded, "body")
	switch {
	case output.Valid():
		return run.Complete(consumed, output)
	case turn.RequestedTermination.Valid():
		return run.Terminate(consumed)
	default:
		return run.Fail(consumed, failure)
	}
}
