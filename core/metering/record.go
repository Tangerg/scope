package metering

import (
	"context"
	"crypto/rand"
	"errors"

	"github.com/Tangerg/scope/core/chat"
	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/invocation"
)

// Recorder observes calls without owning their execution. Its zero value
// preserves execution evidence but constructs no receipts.
type Recorder struct {
	accept func(Receipt) error
}

// NewRecorder delivers validated values to accept. Concurrent callers require
// a concurrency-safe callback.
func NewRecorder(accept func(Receipt) error) Recorder {
	return Recorder{accept: accept}
}

type recordKey struct{}

// WithContext passes the recorder to nested calls.
func (r Recorder) WithContext(ctx context.Context) context.Context {
	return context.WithValue(ctx, recordKey{}, r)
}

func FromContext(ctx context.Context) Recorder {
	r, _ := ctx.Value(recordKey{}).(Recorder)
	return r
}

// Record publishes an existing observation without assigning another identity.
func (r Recorder) Record(receipt Receipt) error {
	return r.record(func() Receipt { return receipt })
}

// RecordLocal records work known to consume no model tokens.
func (r Recorder) RecordLocal(source Source) error {
	return r.record(func() Receipt {
		return Receipt{ID: rand.Text(), Source: source, Counts: Counts{Input: Reported(0), Output: Reported(0)}}
	})
}

func (r Recorder) record(build func() Receipt) error {
	if r.accept == nil {
		return nil
	}
	receipt := build()
	if err := receipt.Validate(); err != nil {
		return err
	}
	return r.accept(receipt)
}

// RecordChat preserves the observed generation even if the call also failed.
func (r Recorder) RecordChat(source Source, binding string, response *chat.Response, callErr error) error {
	return r.call(response != nil, callErr, func() Receipt { return Chat(source, binding, response) })
}

func (r Recorder) RecordDecision(binding string, response *coredecision.Response, callErr error) error {
	return r.call(response != nil, callErr, func() Receipt { return DecisionCall(binding, response) })
}

func (r Recorder) RecordEmbedding(response *embedding.Response, callErr error) error {
	return r.call(response != nil, callErr, func() Receipt {
		receipt := Receipt{ID: rand.Text(), Source: Embedding}
		if response != nil && response.Metadata != nil {
			receipt.Model = response.Metadata.Model
			if usage := response.Metadata.Usage; usage != nil {
				receipt.Counts = Counts{Input: Reported(usage.InputTokens), Output: Reported(0)}
			}
		}
		return receipt
	})
}

// A declined call creates no charge. Recording can fail independently, but
// cannot turn a dispatch into a rejection or erase the provider error.
func (r Recorder) call(observed bool, callErr error, build func() Receipt) error {
	if observed {
		callErr = invocation.OutputObserved.Reconcile(callErr)
	} else if invocation.ClassifyFailure(callErr) == invocation.FailureNotExecuted {
		return callErr
	}
	if err := r.record(build); err != nil {
		kind := invocation.ClassifyFailure(callErr)
		if callErr == nil {
			kind = invocation.FailureFailed
		}
		return &invocation.Failure{Kind: kind, Cause: errors.Join(callErr, err)}
	}
	return callErr
}
