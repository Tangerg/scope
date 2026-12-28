package session

import (
	"context"

	"github.com/Tangerg/scope/otel/errortelemetry"
	"github.com/Tangerg/scope/session"
)

type turnStore struct {
	middleware Middleware
	next       session.TurnStore
}

func (t turnStore) BeginTurn(ctx context.Context, key session.TurnKey, intent session.TurnIntent) (turn session.Turn, err error) {
	ctx, observation, err := t.middleware.start(ctx, operationBeginTurn, key.Conversation)
	if err != nil {
		return turn, err
	}
	defer errortelemetry.Finish(&err, observation.finish)
	return t.next.BeginTurn(ctx, key, intent)
}

func (t turnStore) LoadTurn(ctx context.Context, key session.TurnKey) (turn session.Turn, err error) {
	ctx, observation, err := t.middleware.start(ctx, operationLoadTurn, key.Conversation)
	if err != nil {
		return turn, err
	}
	defer errortelemetry.Finish(&err, observation.finish)
	return t.next.LoadTurn(ctx, key)
}

func (t turnStore) CompleteTurn(ctx context.Context, key session.TurnKey, completion session.TurnCompletion) (err error) {
	ctx, observation, err := t.middleware.start(ctx, operationCompleteTurn, key.Conversation)
	if err != nil {
		return err
	}
	defer errortelemetry.Finish(&err, observation.finish)
	return t.next.CompleteTurn(ctx, key, completion)
}
