package coordination

import (
	"context"
	"fmt"
	"iter"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

type firstSuccessState struct {
	Proposals     []run.ChildSpec `json:"proposals,omitempty"`
	Calls         []candidateCall `json:"calls,omitempty"`
	Winner        *uint32         `json:"winner,omitzero"`
	cancellations cancellationBatch
	cursor        child.Cursor
}

// Once starts have been declared, their effects own the full specs. Only
// each key and its outstanding invocation take part in choosing and draining.
type candidateCall struct {
	Key        run.ChildKey     `json:"key"`
	Invocation child.Invocation `json:"invocation"`
}

func (f *firstSuccessState) batch() child.Batch {
	return f.cursor.Batch(len(f.Calls), func(index int) *child.Invocation { return &f.Calls[index].Invocation }, func(index int) (run.ChildKey, error) { return f.Calls[index].Key, nil })
}

func (f *firstSuccessState) drained() bool {
	return len(f.cancellations.pending) == 0 && f.batch().Drained()
}

func (f *firstSuccessState) restore(ctx context.Context, policy FirstSuccess, point run.RestorePoint) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(f.Proposals) != 0 {
		if len(f.Calls) != 0 || f.Winner != nil {
			return ErrInvalidExecutionState
		}
		if err := validateCandidateKeys(f.Proposals, policy.MaxCandidates, func(s run.ChildSpec) run.ChildKey { return s.Key }); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
		}
		return awaited.None(point, ErrInvalidExecutionState)
	}
	if err := validateCandidateKeys(f.Calls, policy.MaxCandidates, func(c candidateCall) run.ChildKey { return c.Key }); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
	}
	batch := f.batch()
	if f.Winner == nil {
		declared, err := batch.Restore(ctx, point)
		if err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
		}
		if declared > 1 {
			return ErrInvalidExecutionState
		}
	} else {
		if uint64(*f.Winner) >= uint64(len(f.Calls)) {
			return ErrInvalidExecutionState
		}
		if err := batch.RestoreAdmitted(ctx, point.Process()); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
		}
		if err := f.cancellations.restore(point, f.Calls, *f.Winner); err != nil {
			return err
		}
	}
	// The Step that drained every obligation already returned a terminal result.
	if f.drained() {
		return ErrInvalidExecutionState
	}
	if !batch.Admitted() {
		return nil
	}
	candidates := f.Calls
	if f.Winner != nil {
		// Another accepted candidate may have finished while cancellation drained.
		i := int(*f.Winner)
		candidates = candidates[i : i+1]
	}
	selected, err := policy.firstAccepted(ctx, slices.All(candidates))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("%w: candidate acceptance: %w", ErrInvalidExecutionState, err)
	}
	if (selected != nil) != (f.Winner != nil) {
		return ErrInvalidExecutionState
	}
	return nil
}

func validateCandidateKeys[T any](candidates []T, maximum uint32, keyOf func(T) run.ChildKey) error {
	if len(candidates) == 0 || uint64(len(candidates)) > uint64(maximum) {
		return fmt.Errorf("competition requires between 1 and %d candidates", maximum)
	}
	keys := make(map[run.ChildKey]struct{}, len(candidates))
	for _, candidate := range candidates {
		key := keyOf(candidate)
		if !key.Valid() {
			return fmt.Errorf("candidate key is required")
		}
		if _, exists := keys[key]; exists {
			return fmt.Errorf("duplicate candidate key %q", key)
		}
		keys[key] = struct{}{}
	}
	return nil
}

// Exits within one turn compete in proposal order regardless of delivery order.
func exitsInOrder(calls []candidateCall, indices []int) iter.Seq2[int, candidateCall] {
	slices.Sort(indices)
	return func(yield func(int, candidateCall) bool) {
		for _, index := range indices {
			if !yield(index, calls[index]) {
				return
			}
		}
	}
}

func (f firstSuccessState) result() FirstSuccessResult {
	result := FirstSuccessResult{Winner: f.Winner, Candidates: make([]CandidateResult, len(f.Calls))}
	for index, call := range f.Calls {
		if outcome := call.Invocation.Termination(); outcome.Valid() {
			result.Candidates[index].Outcome = &outcome
		} else {
			result.Candidates[index].Rejection = new(call.Invocation.Rejection())
		}
	}
	return result
}
