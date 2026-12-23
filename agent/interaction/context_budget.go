package interaction

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

type BudgetedPreparerConfig struct {
	Budget chat.RequestBudget
	// Reducer prepares a replacement for a request over Budget. Without a
	// Reducer, such a request fails the preparation.
	Reducer ContextPreparer
}

// BudgetedPreparer keeps every request within a budget. It leaves a request
// that fits unchanged and fails a replacement that does not.
type BudgetedPreparer struct{ config BudgetedPreparerConfig }

var _ ContextPreparer = (*BudgetedPreparer)(nil)

func NewBudgetedPreparer(config BudgetedPreparerConfig) (*BudgetedPreparer, error) {
	if !config.Budget.Valid() {
		return nil, fmt.Errorf("%w: context budget is required", ErrInvalidConfig)
	}
	if config.Reducer != nil && lo.IsNil(config.Reducer) {
		return nil, fmt.Errorf("%w: context reducer is typed nil", ErrInvalidConfig)
	}
	return &BudgetedPreparer{config: config}, nil
}

func (b *BudgetedPreparer) PrepareContext(ctx context.Context, call ContextInvocation) (PreparedContext, error) {
	original, err := call.RequestFor(PreparedContext{})
	if err != nil {
		return PreparedContext{}, err
	}
	limit, err := b.config.Budget.Check(ctx, original)
	if err != nil || limit == nil {
		return PreparedContext{}, err
	}
	if b.config.Reducer == nil {
		return PreparedContext{}, &invocation.Failure{Kind: invocation.FailureFailed, Cause: limit}
	}
	prepared, err := b.config.Reducer.PrepareContext(ctx, call)
	if err != nil {
		return PreparedContext{}, invocation.PrerequisiteCompleted.Reconcile(err)
	}
	sent, err := call.RequestFor(prepared)
	if err != nil {
		return PreparedContext{}, &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
	}
	limit, err = b.config.Budget.Check(ctx, sent)
	if err != nil {
		return PreparedContext{}, invocation.PrerequisiteCompleted.Reconcile(err)
	}
	if limit != nil {
		return PreparedContext{}, &invocation.Failure{Kind: invocation.FailureFailed, Cause: limit}
	}
	return prepared, nil
}
