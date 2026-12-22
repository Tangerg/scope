package session

import (
	"context"

	"github.com/Tangerg/scope/otel/errortelemetry"
	coresession "github.com/Tangerg/scope/session"
)

type turnStore struct {
	middleware Middleware
	next       coresession.TurnStore
}

func (t turnStore) BeginTurn(ctx context.Context, key coresession.TurnKey, intent coresession.TurnIntent) (turn coresession.Turn, err error) {
	ctx, observation, err := t.middleware.start(ctx, operationBeginTurn, key.Conversation)
	if err != nil {
		return turn, err
	}
	defer errortelemetry.Finish(&err, observation.finish)
	return t.next.BeginTurn(ctx, key, intent)
}

func (t turnStore) LoadTurn(ctx context.Context, key coresession.TurnKey) (turn coresession.Turn, err error) {
	ctx, observation, err := t.middleware.start(ctx, operationLoadTurn, key.Conversation)
	if err != nil {
		return turn, err
	}
	defer errortelemetry.Finish(&err, observation.finish)
	return t.next.LoadTurn(ctx, key)
}

func (t turnStore) CompleteTurn(ctx context.Context, key coresession.TurnKey, completion coresession.TurnCompletion) (err error) {
	ctx, observation, err := t.middleware.start(ctx, operationCompleteTurn, key.Conversation)
	if err != nil {
		return err
	}
	defer errortelemetry.Finish(&err, observation.finish)
	return t.next.CompleteTurn(ctx, key, completion)
}
