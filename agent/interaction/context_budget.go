package interaction

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

type BudgetedContextConfig struct {
	Budget chat.RequestBudget
	// Reducer prepares a replacement when the full request exceeds its budget.
	Reducer ContextReducer
}

// BudgetedContext checks requests inside a preparation Effect, including
// requests unchanged by the optional reducer. A replacement is counted again,
// as the request it sends.
type BudgetedContext struct{ config BudgetedContextConfig }

var _ ContextPreparer = (*BudgetedContext)(nil)

func NewBudgetedContext(config BudgetedContextConfig) (*BudgetedContext, error) {
	if !config.Budget.Valid() {
		return nil, fmt.Errorf("%w: context budget is required", ErrInvalidConfig)
	}
	if config.Reducer != nil && lo.IsNil(config.Reducer) {
		return nil, fmt.Errorf("%w: context reducer is typed nil", ErrInvalidConfig)
	}
	return &BudgetedContext{config: config}, nil
}

func (b *BudgetedContext) PreparationTrigger() func(uint64, *chat.Request) bool {
	return func(uint64, *chat.Request) bool { return true }
}

func (b *BudgetedContext) PrepareContext(ctx context.Context, call ContextInvocation) (PreparedContext, error) {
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
