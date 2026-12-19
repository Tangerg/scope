package session

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"iter"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

// MiddlewareConfig binds history to one explicit partition. Calls that do not
// use history should use the undecorated model.
type MiddlewareConfig struct {
	Reader         Reader
	Writer         Writer
	ConversationID ConversationID
	// Budget optionally admits the complete request after inserting history.
	Budget chat.RequestBudget
}

// Middleware replays and persists history around synchronous and streaming
// chat capabilities. It is immutable and as safe for concurrent use as its
// Reader and Writer, but it does not serialize Read/model/Append turns of one conversation.
// Its zero value is invalid; construct it with NewMiddleware.
type Middleware struct {
	reader         Reader
	writer         Writer
	conversationID ConversationID
	budget         chat.RequestBudget
}

func NewMiddleware(config MiddlewareConfig) (Middleware, error) {
	if lo.IsNil(config.Reader) {
		return Middleware{}, ErrNilReader
	}
	if lo.IsNil(config.Writer) {
		return Middleware{}, ErrNilWriter
	}
	if err := config.ConversationID.Validate(); err != nil {
		return Middleware{}, err
	}
	return Middleware{reader: config.Reader, writer: config.Writer, conversationID: config.ConversationID, budget: config.Budget}, nil
}

// Call is a [chat.CallMiddleware]. The response result is the canonical
// assistant message persisted to session. Bound calls reject invalid complete
// responses before applying the history retention policy.
func (m Middleware) Call(next chat.Model) chat.Model {
	return chat.ModelFunc(func(ctx context.Context, request *chat.Request) (*chat.Response, error) {
		prepared, fresh, err := m.prepare(ctx, request)
		if err != nil {
			return nil, err
		}
		response, err := next.Call(ctx, prepared)
		if err != nil {
			return response, m.generationError(err, response != nil)
		}
		if err := response.Validate(); err != nil {
			return response, fmt.Errorf("session: middleware: model response: %w", err)
		}
		if err := m.persist(ctx, fresh, response.Output.Message); err != nil {
			return response, err
		}
		return response, nil
	})
}

// Stream is a [chat.StreamMiddleware]. History I/O remains lazy: no read occurs
// until the returned sequence is iterated. Fresh input and the accumulated
// assistant response are persisted only after natural, error-free completion.
func (m Middleware) Stream(next chat.Streamer) chat.Streamer {
	return chat.StreamerFunc(func(ctx context.Context, request *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
		return func(yield func(*chat.ResponseDelta, error) bool) {
			m.streamTurn(ctx, next, request, yield)
		}
	})
}

func (m Middleware) streamTurn(
	ctx context.Context,
	next chat.Streamer,
	request *chat.Request,
	yield func(*chat.ResponseDelta, error) bool,
) {
	prepared, fresh, err := m.prepare(ctx, request)
	if err != nil {
		yield(nil, err)
		return
	}
	sequence := next.Stream(ctx, prepared)
	if sequence == nil {
		yield(nil, chat.ErrNilStream)
		return
	}

	var accumulator chat.ResponseAccumulator
	for delta, streamErr := range sequence {
		if streamErr != nil {
			yield(nil, m.generationError(streamErr, accumulator.HasDeltas()))
			return
		}
		if addErr := accumulator.Add(delta); addErr != nil {
			yield(nil, fmt.Errorf("session: middleware: accumulate stream: %w", addErr))
			return
		}
		if !yield(delta, nil) {
			return
		}
	}
	response, err := accumulator.Response()
	if err != nil {
		yield(nil, fmt.Errorf("session: middleware: complete stream: %w", err))
		return
	}
	if err := m.persist(ctx, fresh, response.Output.Message); err != nil {
		yield(nil, err)
	}
}

func (m Middleware) prepare(
	ctx context.Context,
	request *chat.Request,
) (*chat.Request, historyMessages, error) {
	prepared, fresh, err := m.replay(ctx, request)
	if err != nil {
		return nil, nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	if m.budget.Valid() {
		if err := m.budget.Check(ctx, prepared); err != nil {
			if errors.Is(err, chat.ErrContextLimit) {
				return nil, nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
			}
			return nil, nil, err
		}
	}
	return prepared, fresh, nil
}

// An admitted budget may already have called the provider's counting endpoint.
// A later generation rejection cannot prove the whole invocation did no work.
func (m Middleware) generationError(err error, hasOutput bool) error {
	if hasOutput {
		return invocation.OutputObserved.Reconcile(err)
	}
	if m.budget.Valid() {
		return invocation.PrerequisiteCompleted.Reconcile(err)
	}
	return err
}

func (m Middleware) replay(ctx context.Context, request *chat.Request) (*chat.Request, historyMessages, error) {
	if err := request.Validate(); err != nil {
		return nil, nil, fmt.Errorf("session: middleware: prepare request: %w", err)
	}
	prepared := request.Clone()
	systems, fresh, err := historyMessages(prepared.Messages).openTurn()
	if err != nil {
		return nil, nil, err
	}
	stored, err := m.reader.Read(ctx, m.conversationID)
	if err != nil {
		return nil, nil, fmt.Errorf("session: middleware: read history: %w", err)
	}
	if err := historyMessages(stored).validate(); err != nil {
		return nil, nil, fmt.Errorf("session: middleware: stored history: %w", err)
	}

	freshSnapshot := fresh.clone()
	// Inserting admitted non-system messages preserves the validated prefix.
	prepared.Messages = make([]chat.Message, 0, len(systems)+len(stored)+len(fresh))
	prepared.Messages = append(prepared.Messages, systems...)
	prepared.Messages = append(prepared.Messages, stored...)
	prepared.Messages = append(prepared.Messages, fresh...)
	return prepared, freshSnapshot, nil
}

func (m Middleware) persist(
	ctx context.Context,
	fresh historyMessages,
	assistant *chat.Message,
) error {
	if !completesTurn(assistant) {
		return nil
	}
	messages := append(fresh, *assistant)
	batch, err := NewBatch(m.conversationID, AppendID(rand.Text()), messages...)
	if err != nil {
		return &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
	}
	receipt, err := m.writer.Append(ctx, batch)
	confirmed := receipt.ValidateFor(batch) == nil
	if !confirmed && (err == nil || receipt != (Receipt{})) {
		err = errors.Join(err, ErrInvalidReceipt)
		receipt = Receipt{}
	}
	if err != nil {
		failure := &CommitError{batch: batch, receipt: receipt, cause: err}
		kind := invocation.FailureUnknown
		if confirmed || errors.Is(err, ErrConversationClosed) || errors.Is(err, ErrAppendConflict) {
			kind = invocation.FailureFailed
		}
		return &invocation.Failure{Kind: kind, Cause: failure}
	}
	return nil
}
