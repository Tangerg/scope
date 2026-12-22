package coordination

import (
	"context"
	"fmt"
	"iter"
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
	batch := f.state.batch()
	selecting := f.state.Winner == nil && batch.Admitted()
	var exits []int
	for _, message := range turn.Messages.All {
		if completion, ok := message.(run.Completion); ok && f.state.Winner != nil {
			if err := f.state.cancellations.accept(completion); err != nil {
				return run.Transition{}, err
			}
			continue
		}
		index, err := batch.Accept(message)
		if err != nil {
			return run.Transition{}, err
		}
		if index < 0 {
			return run.Transition{}, ErrInvalidProtocol
		}
		if selecting {
			exits = append(exits, index)
		}
	}
	var effects []run.Effect
	if f.state.Winner == nil && batch.Admitted() {
		// The last start admits every early exit. Later turns only judge the
		// exits they received, including the first turn after a validated restore.
		contenders := iter.Seq[int](f.state.positions)
		if selecting {
			// Exits within one turn compete in proposal order regardless of delivery order.
			slices.Sort(exits)
			contenders = slices.Values(exits)
		}
		winner, err := f.state.firstAccepted(ctx, f.definition.accept, contenders)
		if err != nil {
			return run.Transition{}, err
		}
		if winner != nil {
			f.state.Winner = winner
			effects, err = f.cancelRemaining(turn)
			if err != nil {
				return run.Transition{}, err
			}
		}
	}
	consumed := uint32(turn.Messages.Len())
	if f.state.drained() {
		return f.complete(consumed)
	}
	return run.Yield(consumed, effects)
}

func (f *firstSuccessExecution) start(turn run.Turn) (run.Transition, error) {
	if turn.Messages.Len() != 0 {
		return run.Transition{}, ErrInvalidProtocol
	}
	effects := make([]run.Effect, len(f.state.candidates))
	f.state.Calls = make([]child.Invocation, len(f.state.candidates))
	for index, candidate := range f.state.candidates {
		effect, err := run.NewChildStartEffect(candidate)
		if err != nil {
			return run.Transition{}, err
		}
		effects[index], f.state.Calls[index] = effect, child.Pending()
	}
	f.state.cursor = child.NewCursor(turn)
	return run.Yield(0, effects)
}

func (f *firstSuccessExecution) cancelRemaining(turn run.Turn) ([]run.Effect, error) {
	var effects []run.Effect
	for _, call := range f.state.Calls {
		process := call.Process()
		if !process.Valid() {
			continue
		}
		effect, err := run.NewChildCancelEffect(process, competitionWonReason)
		if err != nil {
			return nil, err
		}
		effects = append(effects, effect)
	}
	if len(effects) != 0 {
		pending := make([]bool, len(effects))
		for i := range pending {
			pending[i] = true
		}
		f.state.cancellations = cancellationBatch{process: turn.Process, step: turn.Step, pending: pending}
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
