package session

import (
	"context"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/otel/errortelemetry"
	coresession "github.com/Tangerg/scope/session"
)

func (m Middleware) Turns(next coresession.TurnStore) coresession.TurnStore {
	if lo.IsNil(next) {
		return nil
	}
	return turnStore{middleware: m, next: next}
}

type turnStore struct {
	middleware Middleware
	next       coresession.TurnStore
}

func (t turnStore) BeginTurn(ctx context.Context, key coresession.TurnKey, intent coresession.TurnIntent) (turn coresession.Turn, err error) {
	if validationErr := t.middleware.validate(); validationErr != nil {
		return turn, validationErr
	}
	ctx, observation := t.middleware.start(ctx, operationBeginTurn, key.Conversation)
	defer errortelemetry.Finish(&err, observation.finish)
	return t.next.BeginTurn(ctx, key, intent)
}

func (t turnStore) LoadTurn(ctx context.Context, key coresession.TurnKey) (turn coresession.Turn, err error) {
	if validationErr := t.middleware.validate(); validationErr != nil {
		return turn, validationErr
	}
	ctx, observation := t.middleware.start(ctx, operationLoadTurn, key.Conversation)
	defer errortelemetry.Finish(&err, observation.finish)
	return t.next.LoadTurn(ctx, key)
}

func (t turnStore) CompleteTurn(ctx context.Context, key coresession.TurnKey, completion coresession.TurnCompletion) (err error) {
	if validationErr := t.middleware.validate(); validationErr != nil {
		return validationErr
	}
	ctx, observation := t.middleware.start(ctx, operationCompleteTurn, key.Conversation)
	defer errortelemetry.Finish(&err, observation.finish)
	return t.next.CompleteTurn(ctx, key, completion)
}
