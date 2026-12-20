package session_test

import (
	"context"
	"errors"
	"iter"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/session"
)

type inputCounter func(context.Context, *chat.Request) (int64, error)

func (i inputCounter) CountInputTokens(ctx context.Context, r *chat.Request) (int64, error) {
	return i(ctx, r)
}

func TestSessionBudgetAdmitsTheReplayedRequestBeforeGeneration(t *testing.T) {
	store := &recordingStore{read: []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("earlier")), chat.NewAssistantMessage(chat.NewTextPart("answered")),
	}}
	request := mustRequest(t, chat.NewSystemMessage("rule"), chat.NewUserMessage(chat.NewTextPart("next")))
	request.Options.OutputFormat = &chat.OutputFormat{Type: chat.OutputFormatJSON}
	request.Options.MaxOutputTokens = new(int64(8))
	var counts int
	var cost int64 = 13
	var countErr error
	budget, err := chat.NewRequestBudget(chat.RequestBudgetConfig{ContextTokens: 20, OutputReserve: 4,
		Counter: inputCounter(func(_ context.Context, prepared *chat.Request) (int64, error) {
			counts++
			if len(prepared.Messages) != 4 || prepared.Messages[0].Text() != "rule" || prepared.Messages[1].Text() != "earlier" ||
				prepared.Messages[3].Text() != "next" || prepared.Options.OutputFormat.Type != chat.OutputFormatJSON {
				t.Fatalf("counter received an incomplete request: %+v", prepared)
			}
			return cost, countErr
		})})
	if err != nil {
		t.Fatal(err)
	}
	middleware, err := session.NewMiddleware(session.MiddlewareConfig{ConversationID: "conversation-1", Reader: store, Writer: store, Budget: budget})
	if err != nil {
		t.Fatal(err)
	}
	rejected := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("generation rejected")}
	var calls int
	call := middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		calls++
		return nil, rejected
	}))
	stream := middleware.Stream(chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
		calls++
		return func(yield func(*chat.ResponseDelta, error) bool) { yield(nil, rejected) }
	}))
	check := func(want error, kind invocation.FailureKind) {
		t.Helper()
		if res, err := call.Call(t.Context(), request); res != nil || !errors.Is(err, want) || invocation.ClassifyFailure(err) != kind {
			t.Fatalf("call returned %+v, %v", res, err)
		}
		before := counts
		sequence := stream.Stream(t.Context(), request)
		if counts != before {
			t.Fatal("constructing a stream counted the request")
		}
		var errorsSeen int
		for delta, err := range sequence {
			if delta != nil || !errors.Is(err, want) || invocation.ClassifyFailure(err) != kind {
				t.Fatalf("stream returned %+v, %v", delta, err)
			}
			errorsSeen++
		}
		if errorsSeen != 1 || counts != before+1 {
			t.Fatalf("stream counts: %d errors, %d measurements", errorsSeen, counts-before)
		}
	}
	check(chat.ErrContextLimit, invocation.FailureFailed)
	countErr = errors.New("counting interrupted")
	check(countErr, invocation.FailureUnknown)
	countErr = errors.Join(chat.ErrContextLimit, countErr)
	check(countErr, invocation.FailureUnknown)
	countErr = chat.ErrContextLimit
	check(countErr, invocation.FailureUnknown)
	countErr = &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("counter rejected input locally")}
	check(countErr, invocation.FailureNotExecuted)
	if calls != 0 {
		t.Fatal("rejected budgets reached generation")
	}
	countErr, cost = nil, 12
	check(rejected, invocation.FailureFailed)
	if _, writes := store.counts(); writes != 0 || calls != 2 || len(request.Messages) != 2 {
		t.Fatalf("writes %d, generation calls %d, caller messages %d", writes, calls, len(request.Messages))
	}
}

func TestObservedGenerationOutranksBudgetEvidence(t *testing.T) {
	refused := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("declined after output")}
	request := mustRequest(t, chat.NewUserMessage(chat.NewTextPart("question")))
	admitted, err := chat.NewRequestBudget(chat.RequestBudgetConfig{ContextTokens: 20, OutputReserve: 2, Counter: inputCounter(func(context.Context, *chat.Request) (int64, error) { return 4, nil })})
	if err != nil {
		t.Fatal(err)
	}
	for _, budget := range []chat.RequestBudget{{}, admitted} {
		store := new(recordingStore)
		m, err := session.NewMiddleware(session.MiddlewareConfig{Reader: store, Writer: store, ConversationID: "evidence", Budget: budget})
		if err != nil {
			t.Fatal(err)
		}
		call := m.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			return response(chat.NewAssistantMessage(chat.NewTextPart("observed"))), refused
		}))
		if got, err := call.Call(t.Context(), request); got == nil || !errors.Is(err, refused) || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
			t.Fatalf("call with budget=%t returned %v, %v", budget.Valid(), got, err)
		}
		stream := m.Stream(chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
			return func(yield func(*chat.ResponseDelta, error) bool) {
				if yield(chunk("partial", ""), nil) {
					yield(chunk("invalid", ""), refused)
				}
			}
		}))
		count := 0
		for delta, err := range stream.Stream(t.Context(), request) {
			count++
			if count == 1 && delta != nil && err == nil {
				continue
			}
			if count != 2 || delta != nil || !errors.Is(err, refused) || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
				t.Fatalf("stream with budget=%t returned %v, %v", budget.Valid(), delta, err)
			}
		}
		if _, writes := store.counts(); writes != 0 || count != 2 {
			t.Fatalf("got %d yields and %d writes", count, writes)
		}
	}
}

func TestSessionCounterCannotRewriteGeneration(t *testing.T) {
	store := &recordingStore{}
	req := mustRequest(t, chat.NewUserMessage(chat.NewTextPart("work")))
	req.Options.Temperature = new(0.2)
	budget, err := chat.NewRequestBudget(chat.RequestBudgetConfig{
		ContextTokens: 20, OutputReserve: 4,
		Counter: inputCounter(func(_ context.Context, r *chat.Request) (int64, error) {
			r.Messages[0].Parts[0].Text = "counter"
			*r.Options.Temperature = 1
			return 10, nil
		}),
	})
	if err != nil {
		t.Fatal(err)
	}
	middleware, err := session.NewMiddleware(session.MiddlewareConfig{ConversationID: "test", Reader: store, Writer: store, Budget: budget})
	if err != nil {
		t.Fatal(err)
	}
	declined := errors.New("done")
	model := middleware.Call(chat.ModelFunc(func(_ context.Context, r *chat.Request) (*chat.Response, error) {
		if r.Messages[0].Text() != "work" || *r.Options.Temperature != 0.2 {
			t.Fatalf("counter changed generation: %v %.1f", r.Messages[0].Text(), *r.Options.Temperature)
		}
		return nil, declined
	}))
	if _, err = model.Call(t.Context(), req); !errors.Is(err, declined) {
		t.Fatal(err)
	}
}
