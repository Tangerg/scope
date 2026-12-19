package coordination

import (
	"context"
	"fmt"
	"iter"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

type firstSuccessState struct {
	Proposals     []run.ChildSpec `json:"proposals,omitempty"`
	Calls         []candidateCall `json:"calls,omitempty"`
	Winner        *uint32         `json:"winner,omitzero"`
	Cancellations []run.EffectID  `json:"cancellations,omitempty"`
}

// Once starts have been declared, their effects own the full specs. Only
// each key and its outstanding invocation take part in choosing and draining.
type candidateCall struct {
	Key        run.ChildKey     `json:"key"`
	Invocation child.Invocation `json:"invocation"`
}

func (f firstSuccessState) batch() child.Batch {
	return child.Batch{Size: len(f.Calls), At: func(index int) *child.Invocation { return &f.Calls[index].Invocation }}
}

func (f firstSuccessState) validate(ctx context.Context, policy FirstSuccess) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(f.Proposals) != 0 {
		if len(f.Calls) != 0 || f.Winner != nil || len(f.Cancellations) != 0 {
			return ErrInvalidExecutionState
		}
		if err := validateCandidateKeys(f.Proposals, policy.MaxCandidates, func(s run.ChildSpec) run.ChildKey { return s.Key }); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
		}
		return nil
	}
	if err := validateCandidateKeys(f.Calls, policy.MaxCandidates, func(c candidateCall) run.ChildKey { return c.Key }); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
	}
	parent, err := f.batch().Parent(ctx, func(i int) (run.ChildKey, error) { return f.Calls[i].Key, nil })
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
	}
	if err = f.validateCancellations(parent); err != nil {
		return err
	}
	// The Step that drained every obligation already returned a terminal result.
	if f.drained() {
		return ErrInvalidExecutionState
	}
	if !f.admitted() {
		if f.Winner != nil {
			return ErrInvalidExecutionState
		}
		return nil
	}
	candidates := f.Calls
	if f.Winner != nil {
		if uint64(*f.Winner) >= uint64(len(candidates)) {
			return ErrInvalidExecutionState
		}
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

func (f firstSuccessState) validateCancellations(parent run.ProcessID) error {
	if len(f.Cancellations) != 0 && (f.Winner == nil || len(f.Cancellations) >= len(f.Calls)) {
		return ErrInvalidExecutionState
	}
	var previous run.EffectID
	for _, id := range f.Cancellations {
		if parent.Valid() && id.Process != parent || uint64(id.Index)+1 >= uint64(len(f.Calls)) {
			return ErrInvalidExecutionState
		}
		if previous.Valid() && (previous.Process != id.Process || previous.Step != id.Step || previous.Index >= id.Index) {
			return ErrInvalidExecutionState
		}
		previous = id
	}
	return nil
}

// Exits within one turn compete in proposal order regardless of delivery order.
func (f firstSuccessState) exitsInOrder(indices []int) iter.Seq2[int, candidateCall] {
	slices.Sort(indices)
	return func(yield func(int, candidateCall) bool) {
		for _, index := range indices {
			if !yield(index, f.Calls[index]) {
				return
			}
		}
	}
}

func (f firstSuccessState) drained() bool {
	if len(f.Calls) == 0 || len(f.Cancellations) != 0 {
		return false
	}
	for _, call := range f.Calls {
		if !call.Invocation.Done() {
			return false
		}
	}
	return true
}

func (f firstSuccessState) admitted() bool {
	for _, call := range f.Calls {
		if call.Invocation.Request().Valid() {
			return false
		}
	}
	return len(f.Calls) > 0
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
