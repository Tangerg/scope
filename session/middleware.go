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

type MiddlewareConfig struct {
	Reader         Reader
	Writer         Writer
	ConversationID ConversationID
	// Budget, if set, checks each request together with its history before the
	// model call. A refused request leaves the history unchanged.
	Budget chat.RequestBudget
}

// Middleware adds the history of one conversation to the requests of a chat
// model and appends each completed turn to it.
//
// A request holds the system messages and one open turn, which starts with a
// user message. The history holds the turns before it. If the response has no
// tool calls, it completes the turn, and Middleware appends the open turn and
// the response in one [Batch].
//
// Middleware is safe for concurrent use if its Reader and Writer are, but it
// does not order the turns of a conversation. The zero value is invalid.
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

// Call is a [chat.CallMiddleware]. If the append fails, the model returns its
// response with a [CommitError].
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
		if err := m.persist(ctx, fresh, response.Message); err != nil {
			return response, err
		}
		return response, nil
	})
}

// Stream is a [chat.StreamMiddleware]. It reads the history when the iteration
// starts, and it appends the turn only if the iteration runs to the end without
// an error. If the append fails, the last error is a [CommitError].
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
	if err := m.persist(ctx, fresh, response.Message); err != nil {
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
		limit, checkErr := m.budget.Check(ctx, prepared)
		if checkErr != nil {
			return nil, nil, invocation.PrerequisiteFailed.Reconcile(checkErr)
		}
		if limit != nil {
			return nil, nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: limit}
		}
	}
	return prepared, fresh, nil
}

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
