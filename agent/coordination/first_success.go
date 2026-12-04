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

// FirstSuccess races candidate children and keeps the first completed one
// Accept admits, canceling the rest. Revision identifies Accept.
type FirstSuccess struct {
	MaxCandidates uint32
	Accept        SuccessPredicate
	Revision      string
}

func (FirstSuccess) coordinationPolicy() {}

// SuccessPredicate decides whether a completed candidate wins the
// competition. It runs during selection and checkpoint validation, so it must
// be deterministic and bounded, perform no I/O, and neither mutate nor retain
// its arguments. An error fails the Step or rejects the checkpoint.
// FirstSuccess.Revision covers it.
type SuccessPredicate func(key run.ChildKey, termination run.Termination) (bool, error)

func (f FirstSuccess) firstAccepted(ctx context.Context, candidates iter.Seq2[int, candidateCall]) (*uint32, error) {
	for index, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		outcome := candidate.Invocation.Termination
		if outcome == nil || outcome.Status() != run.StatusCompleted {
			continue
		}
		accepted, err := f.Accept(candidate.Key, *outcome)
		if err != nil {
			return nil, err
		}
		if accepted {
			return new(uint32(index)), nil
		}
	}
	return nil, nil
}

type firstSuccessDefinition struct {
	descriptor run.Descriptor
	policy     FirstSuccess
}

func newFirstSuccess(name, description string, policy FirstSuccess) (*firstSuccessDefinition, error) {
	if policy.MaxCandidates == 0 || policy.Accept == nil || policy.Revision == "" {
		return nil, ErrInvalidConfig
	}
	input, err := jsonschema.For[[]run.ChildSpec]()
	if err != nil {
		return nil, err
	}
	output, err := jsonschema.For[FirstSuccessResult]()
	if err != nil {
		return nil, err
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{Name: name, Description: description, InputSchema: input, OutputSchema: output})
	if err != nil {
		return nil, err
	}
	return &firstSuccessDefinition{descriptor: descriptor, policy: policy}, nil
}

func (f *firstSuccessDefinition) Descriptor() run.Descriptor { return f.descriptor }

func (f *firstSuccessDefinition) Start(input run.Payload) (run.Execution, error) {
	candidates, err := input.Decode[[]run.ChildSpec]()
	if err != nil {
		return nil, fmt.Errorf("%w: decode candidates: %w", run.ErrInvalidPayload, err)
	}
	if err := validateCandidateKeys(candidates, f.policy.MaxCandidates, func(s run.ChildSpec) run.ChildKey { return s.Key }); err != nil {
		return nil, fmt.Errorf("%w: %w", run.ErrInvalidPayload, err)
	}
	return &firstSuccessExecution{definition: f, state: firstSuccessState{Proposals: candidates}}, nil
}

func (f *firstSuccessDefinition) Restore(ctx context.Context, state run.ExecutionState) (run.Execution, error) {
	value, err := restore.Decode(ctx, state, firstSuccessStateKind, ErrInvalidExecutionState, func(ctx context.Context, value firstSuccessState) error {
		return value.validate(ctx, f.policy)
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
	return run.EncodeExecutionState(firstSuccessStateKind, f.state)
}

func (f *firstSuccessExecution) Step(ctx context.Context, turn run.Turn) (run.Transition, error) {
	if err := ctx.Err(); err != nil {
		return run.Transition{}, err
	}
	if len(f.state.Proposals) != 0 {
		return f.start(turn)
	}
	selecting := f.state.Winner == nil && f.state.admitted()
	var exits []int
	for _, message := range turn.Messages {
		index, err := f.accept(message)
		if err != nil {
			return run.Transition{}, err
		}
		if index >= 0 && selecting {
			exits = append(exits, index)
		}
	}
	var effects []run.Effect
	if selecting || f.state.Winner == nil && f.state.admitted() {
		// The last start admits every early exit. Later turns only judge the
		// exits they received, including the first turn after a validated restore.
		candidates := slices.All(f.state.Calls)
		if selecting {
			candidates = f.state.exitsInOrder(exits)
		}
		winner, err := f.definition.policy.firstAccepted(ctx, candidates)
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
	consumed := uint32(len(turn.Messages))
	if f.state.drained() {
		return f.complete(consumed)
	}
	return run.Yield(consumed, effects)
}

func (f *firstSuccessExecution) start(turn run.Turn) (run.Transition, error) {
	if len(turn.Messages) != 0 {
		return run.Transition{}, ErrInvalidProtocol
	}
	effects := make([]run.Effect, 0, len(f.state.Proposals))
	calls := make([]candidateCall, 0, len(f.state.Proposals))
	for _, candidate := range f.state.Proposals {
		invocation, effect, err := child.Start(turn.NextEffectID(effects), candidate)
		if err != nil {
			return run.Transition{}, err
		}
		calls = append(calls, candidateCall{Key: candidate.Key, Invocation: invocation})
		effects = append(effects, effect)
	}
	f.state = firstSuccessState{Calls: calls}
	return run.Yield(0, effects)
}

// accept returns the index of a new exit, or -1 for a settled start or cancellation.
func (f *firstSuccessExecution) accept(message run.Message) (int, error) {
	if completion, ok := message.(run.Completion); ok {
		if index := slices.Index(f.state.Cancellations, completion.Effect); index >= 0 {
			if completion.Outcome.Status() != run.SettlementStatusSucceeded {
				return -1, fmt.Errorf("%w: competition cancellation failed", ErrInvalidProtocol)
			}
			f.state.Cancellations = slices.Delete(f.state.Cancellations, index, index+1)
			return -1, nil
		}
	}
	for index := range f.state.Calls {
		if f.state.Calls[index].Invocation.Done() {
			continue
		}
		accepted, err := f.state.Calls[index].Invocation.Accept(message)
		if err != nil {
			return -1, err
		}
		if accepted {
			if f.state.Calls[index].Invocation.Termination != nil {
				return index, nil
			}
			return -1, nil
		}
	}
	return -1, ErrInvalidProtocol
}

func (f *firstSuccessExecution) cancelRemaining(turn run.Turn) ([]run.Effect, error) {
	var effects []run.Effect
	for _, call := range f.state.Calls {
		if call.Invocation.Process == nil {
			continue
		}
		effect, err := run.NewChildCancelEffect(*call.Invocation.Process, competitionWonReason)
		if err != nil {
			return nil, err
		}
		f.state.Cancellations = append(f.state.Cancellations, turn.NextEffectID(effects))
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
