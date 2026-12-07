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
	Reducer interface {
		PrepareContext(context.Context, ContextInvocation, *chat.Request) ([]chat.Message, error)
	}
}

// BudgetedContext checks requests inside a preparation Effect, including
// requests unchanged by the optional reducer. A replacement is counted again.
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

func (b *BudgetedContext) PrepareContext(ctx context.Context, invocation ContextInvocation, request *chat.Request) ([]chat.Message, error) {
	err := b.config.Budget.Check(ctx, request)
	if err == nil {
		return request.Clone().Messages, nil
	}
	if !errors.Is(err, chat.ErrContextLimit) {
		return nil, err
	}
	if b.config.Reducer == nil {
		return nil, &ContextFailure{Cause: err}
	}
	messages, err := b.config.Reducer.PrepareContext(ctx, invocation, request.Clone())
	if err != nil {
		return nil, err
	}
	if err := chat.ValidateContextReplacement(request.Messages, messages, request.Discovery != nil); err != nil {
		return nil, &ContextFailure{Cause: err}
	}
	prepared := *request
	prepared.Messages = messages
	if err := b.config.Budget.Check(ctx, &prepared); err != nil {
		if errors.Is(err, chat.ErrContextLimit) {
			return nil, &ContextFailure{Cause: err}
		}
		return nil, err
	}
	return prepared.Clone().Messages, nil
}
