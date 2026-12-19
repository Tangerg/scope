package interaction

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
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

func (b *BudgetedContext) PrepareContext(ctx context.Context, invocation ContextInvocation) (PreparedContext, error) {
	err := b.config.Budget.Check(ctx, invocation.Request())
	if err == nil {
		return PreparedContext{Messages: cloneMessages(invocation.preparation.Request.Messages)}, nil
	}
	if !errors.Is(err, chat.ErrContextLimit) {
		return PreparedContext{}, err
	}
	if b.config.Reducer == nil {
		return PreparedContext{}, &ContextFailure{Cause: err}
	}
	prepared, err := b.config.Reducer.PrepareContext(ctx, invocation)
	if err != nil {
		return PreparedContext{}, err
	}
	sent, err := invocation.RequestFor(prepared)
	if err != nil {
		return PreparedContext{}, &ContextFailure{Cause: err}
	}
	if err := b.config.Budget.Check(ctx, sent); err != nil {
		if errors.Is(err, chat.ErrContextLimit) {
			return PreparedContext{}, &ContextFailure{Cause: err}
		}
		return PreparedContext{}, err
	}
	return prepared, nil
}
