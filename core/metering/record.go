package metering

import (
	"context"
	"errors"

	"github.com/Tangerg/scope/core/invocation"
)

type recordKey struct{}

// WithRecorder passes an optional evidence sink to nested calls. It carries no
// execution authority. A result or settlement still owns the durable evidence.
func WithRecorder(ctx context.Context, record func(Receipt) error) context.Context {
	return context.WithValue(ctx, recordKey{}, record)
}

func Record(ctx context.Context, receipt Receipt) error {
	record, ok := ctx.Value(recordKey{}).(func(Receipt) error)
	if !ok || record == nil {
		return nil
	}
	if err := receipt.Validate(); err != nil {
		return err
	}
	return record(receipt)
}

// RecordCall records a dispatched or possibly dispatched model call. A recorder
// failure cannot change the provider's execution evidence or erase its error.
func RecordCall(ctx context.Context, receipt Receipt, callErr error) error {
	kind := invocation.ClassifyFailure(callErr)
	if kind == invocation.FailureNotExecuted {
		return callErr
	}
	if err := Record(ctx, receipt); err != nil {
		if callErr == nil {
			kind = invocation.FailureFailed
		}
		return &invocation.Failure{Kind: kind, Cause: errors.Join(callErr, err)}
	}
	return callErr
}
