package coordination

import (
	"context"
	"fmt"
	"iter"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

// firstSuccessState holds one call per candidate, in the order of the process
// input that proposes them.
type firstSuccessState struct {
	Calls         []child.Invocation `json:"calls"`
	Winner        *uint32            `json:"winner,omitzero"`
	candidates    []run.ChildSpec
	cancellations cancellationBatch
	cursor        child.Cursor
}

func (f *firstSuccessState) batch() child.Batch {
	return f.cursor.Batch(len(f.Calls), func(index int) *child.Invocation { return &f.Calls[index] }, func(index int) (run.ChildKey, error) { return f.candidates[index].Key, nil })
}

func (f *firstSuccessState) positions(yield func(int) bool) {
	for index := range f.Calls {
		if !yield(index) {
			return
		}
	}
}

func (f *firstSuccessState) firstAccepted(ctx context.Context, accept SuccessPredicate, contenders iter.Seq[int]) (*uint32, error) {
	for index := range contenders {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		outcome := f.Calls[index].Termination()
		if outcome.Status() != run.StatusCompleted {
			continue
		}
		accepted, err := accept(f.candidates[index].Key, outcome)
		if err != nil {
			return nil, err
		}
		if accepted {
			return new(uint32(index)), nil
		}
	}
	return nil, nil
}

func (f *firstSuccessState) drained() bool {
	return len(f.cancellations.pending) == 0 && f.batch().Drained()
}

func (f *firstSuccessState) restore(ctx context.Context, accept SuccessPredicate, point run.RestorePoint) error {
	if len(f.Calls) != len(f.candidates) {
		return ErrInvalidExecutionState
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
	contenders := iter.Seq[int](f.positions)
	if f.Winner != nil {
		// Another accepted candidate may have finished while cancellation drained.
		contenders = slices.Values([]int{int(*f.Winner)})
	}
	selected, err := f.firstAccepted(ctx, accept, contenders)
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
