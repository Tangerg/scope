package coordination

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

// firstSuccessState holds one call per candidate, in the order of the process
// input that proposes them.
type firstSuccessState struct {
	Calls      child.Group `json:"calls"`
	Winner     *uint32     `json:"winner,omitzero"`
	candidates []run.ChildSpec
}

func (f *firstSuccessState) firstAccepted(ctx context.Context, accept SuccessPredicate, contenders []int) (*uint32, error) {
	for _, index := range contenders {
		accepted, err := f.accepted(ctx, accept, index)
		if err != nil {
			return nil, err
		}
		if accepted {
			return new(uint32(index)), nil
		}
	}
	return nil, nil
}

func (f *firstSuccessState) accepted(ctx context.Context, accept SuccessPredicate, index int) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	outcome := f.Calls[index].Termination()
	if outcome.Status() != run.StatusCompleted {
		return false, nil
	}
	return accept(f.candidates[index].Key, outcome)
}

func (f *firstSuccessState) restore(ctx context.Context, accept SuccessPredicate, point run.RestorePoint) error {
	// The Step that received the last answer already returned the result.
	if len(f.Calls) != len(f.candidates) || f.Calls.Done() || f.Winner != nil && uint64(*f.Winner) >= uint64(len(f.Calls)) {
		return ErrInvalidExecutionState
	}
	if err := f.Calls.Bind(ctx, point.Process(), func(index int) (run.ChildKey, error) { return f.candidates[index].Key, nil }); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidExecutionState, err)
	}
	if f.Winner == nil {
		if err := awaited.None(point, ErrInvalidExecutionState); err != nil {
			return err
		}
	}
	for index := range f.Calls {
		// Another accepted candidate may have finished while cancellation drained.
		if f.Winner != nil && *f.Winner != uint32(index) {
			continue
		}
		accepted, err := f.accepted(ctx, accept, index)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return fmt.Errorf("%w: candidate acceptance: %w", ErrInvalidExecutionState, err)
		}
		if accepted != (f.Winner != nil) {
			return ErrInvalidExecutionState
		}
	}
	return nil
}

func (f firstSuccessState) result() FirstSuccessResult {
	result := FirstSuccessResult{Winner: f.Winner, Candidates: make([]CandidateResult, len(f.Calls))}
	for index, call := range f.Calls {
		if outcome := call.Termination(); outcome.Valid() {
			result.Candidates[index].Outcome = &outcome
		} else {
			result.Candidates[index].Rejection = new(call.Rejection())
		}
	}
	return result
}
