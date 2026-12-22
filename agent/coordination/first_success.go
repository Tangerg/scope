package coordination

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/internal/strategy/restore"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

const (
	firstSuccessStateKind = "coordination.first_success"
	competitionWonReason  = "another candidate satisfied the competition"
)

type FirstSuccessConfig struct {
	Name          string
	Description   string
	MaxCandidates uint32
	Accept        SuccessPredicate
	// Revision identifies Accept.
	Revision string
}

// CompileFirstSuccess returns the Program that races candidate children and
// keeps the first completed one Accept admits, canceling the rest.
func CompileFirstSuccess(compiler *run.Compiler, config FirstSuccessConfig) (run.Program[[]run.ChildSpec, FirstSuccessResult], error) {
	var zero run.Program[[]run.ChildSpec, FirstSuccessResult]
	if config.MaxCandidates == 0 || config.Accept == nil || config.Revision == "" {
		return zero, ErrInvalidConfig
	}
	input, err := jsonschema.For[[]run.ChildSpec]()
	if err != nil {
		return zero, err
	}
	output, err := jsonschema.For[FirstSuccessResult]()
	if err != nil {
		return zero, err
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{Name: config.Name, Description: config.Description, InputSchema: input, OutputSchema: output})
	if err != nil {
		return zero, err
	}
	return run.Bind[[]run.ChildSpec, FirstSuccessResult](compiler, run.BindingConfig{
		Definition:    &firstSuccessDefinition{descriptor: descriptor, maxCandidates: config.MaxCandidates, accept: config.Accept},
		Revision:      config.Revision,
		Configuration: struct{ MaxCandidates uint32 }{config.MaxCandidates},
	})
}

// SuccessPredicate decides whether a completed candidate wins the
// competition. It runs during selection and checkpoint validation, so it must
// be deterministic and bounded, perform no I/O, and neither mutate nor retain
// its arguments. An error fails the Step or rejects the checkpoint.
// FirstSuccessConfig.Revision covers it.
type SuccessPredicate func(key run.ChildKey, termination run.Termination) (bool, error)

type firstSuccessDefinition struct {
	descriptor    run.Descriptor
	maxCandidates uint32
	accept        SuccessPredicate
}

func (f *firstSuccessDefinition) decodeCandidates(input run.Payload) ([]run.ChildSpec, error) {
	candidates, err := input.Decode[[]run.ChildSpec]()
	if err != nil {
		return nil, fmt.Errorf("%w: decode candidates: %w", run.ErrInvalidPayload, err)
	}
	if len(candidates) == 0 || uint64(len(candidates)) > uint64(f.maxCandidates) {
		return nil, fmt.Errorf("%w: competition requires between 1 and %d candidates", run.ErrInvalidPayload, f.maxCandidates)
	}
	keys := make(map[run.ChildKey]struct{}, len(candidates))
	for _, candidate := range candidates {
		if !candidate.Key.Valid() {
			return nil, fmt.Errorf("%w: candidate key is required", run.ErrInvalidPayload)
		}
		if _, exists := keys[candidate.Key]; exists {
			return nil, fmt.Errorf("%w: duplicate candidate key %q", run.ErrInvalidPayload, candidate.Key)
		}
		keys[candidate.Key] = struct{}{}
	}
	return candidates, nil
}

func (f *firstSuccessDefinition) Descriptor() run.Descriptor { return f.descriptor }

func (f *firstSuccessDefinition) Start(input run.Payload) (run.Execution, error) {
	candidates, err := f.decodeCandidates(input)
	if err != nil {
		return nil, err
	}
	return &firstSuccessExecution{definition: f, state: firstSuccessState{candidates: candidates}}, nil
}

func (f *firstSuccessDefinition) Restore(ctx context.Context, point run.RestorePoint) (run.Execution, error) {
	candidates, err := f.decodeCandidates(point.Input)
	if err != nil {
		return nil, err
	}
	value, err := restore.Decode(ctx, point.State, firstSuccessStateKind, ErrInvalidExecutionState, func(ctx context.Context, value *firstSuccessState) error {
		value.candidates = candidates
		return value.restore(ctx, f.accept, point)
	})
	if err != nil {
		return nil, err
	}
	return &firstSuccessExecution{definition: f, state: value}, nil
}

type firstSuccessExecution struct {
	definition *firstSuccessDefinition
	state      firstSuccessState
}

func (f *firstSuccessExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState(firstSuccessStateKind, f.state)
}

func (f *firstSuccessExecution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if turn.Step == 1 {
		return f.start(turn)
	}
	var answered []int
	for _, message := range turn.Messages.All {
		if _, ok := message.(run.Completion); ok && f.state.Winner != nil {
			// A canceled candidate's own answer says how it ended.
			continue
		}
		index := f.state.Calls.Accept(message)
		if index < 0 {
			return run.Transition{}, ErrInvalidProtocol
		}
		answered = append(answered, index)
	}
	var effects []run.Effect
	if f.state.Winner == nil {
		// Exits within one turn compete in proposal order regardless of delivery order.
		slices.Sort(answered)
		winner, err := f.state.firstAccepted(ctx, f.definition.accept, answered)
		if err != nil {
			return run.Transition{}, err
		}
		if winner != nil {
			f.state.Winner = winner
			if effects, err = f.cancelRemaining(); err != nil {
				return run.Transition{}, err
			}
		}
	}
	consumed := uint32(turn.Messages.Len())
	if f.state.Calls.Done() {
		return f.complete(consumed)
	}
	return run.Yield(consumed, effects)
}

func (f *firstSuccessExecution) start(turn run.Turn) (run.Transition, error) {
	if turn.Messages.Len() != 0 {
		return run.Transition{}, ErrInvalidProtocol
	}
	effects := make([]run.Effect, len(f.state.candidates))
	f.state.Calls = make(child.Group, len(f.state.candidates))
	for index, candidate := range f.state.candidates {
		var err error
		if f.state.Calls[index], effects[index], err = child.Start(turn.Process, candidate); err != nil {
			return run.Transition{}, err
		}
	}
	return run.Yield(0, effects)
}

func (f *firstSuccessExecution) cancelRemaining() ([]run.Effect, error) {
	var effects []run.Effect
	for _, call := range f.state.Calls {
		if call.Done() {
			continue
		}
		effect, err := run.NewChildCancelEffect(call.Process(), competitionWonReason)
		if err != nil {
			return nil, err
		}
		effects = append(effects, effect)
	}
	return effects, nil
}

func (f *firstSuccessExecution) complete(consumed uint32) (run.Transition, error) {
	output, err := run.EncodePayload(f.state.result())
	if err != nil {
		return run.Transition{}, err
	}
	return run.Complete(consumed, output)
}
