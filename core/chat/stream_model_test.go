package chat_test

import (
	"context"
	"errors"
	"iter"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

func TestStreamingModelPreservesKnownGenerationOnLateFailure(t *testing.T) {
	failure := errors.New("postprocessing failed")
	model, err := chat.NewStreamModel(chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
		return func(yield func(*chat.ResponseDelta, error) bool) {
			if yield(&chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewTextDelta("known")}, FinishReason: chat.FinishReasonStop, Metadata: &chat.ResponseMetadata{Usage: &chat.Usage{OutputTokens: 5}}}, nil) {
				yield(nil, failure)
			}
		}
	}))
	if err != nil {
		t.Fatal(err)
	}
	request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart("input")))
	if err != nil {
		t.Fatal(err)
	}
	response, err := model.Call(t.Context(), request)
	if !errors.Is(err, failure) || response == nil || response.Text() != "known" || response.Metadata.Usage.OutputTokens != 5 {
		t.Fatalf("generation and failure: %#v, %v", response, err)
	}
	if _, claimsDiscovery := any(model).(interface {
		ListModels(context.Context, int, int64) ([]string, error)
	}); claimsDiscovery {
		t.Fatal("wire compatibility advertised model discovery")
	}
	if _, claimsCounting := any(model).(interface {
		CountInputTokens(context.Context, *chat.Request) (int64, error)
	}); claimsCounting {
		t.Fatal("wire compatibility advertised input token counting")
	}
}

func TestNilStreamHasOneContractError(t *testing.T) {
	if response, err := chat.Collect(nil); response != nil || !errors.Is(err, chat.ErrNilStream) {
		t.Fatalf("Collect(nil) = %v, %v", response, err)
	}
	model, err := chat.NewStreamModel(chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] { return nil }))
	if err != nil {
		t.Fatal(err)
	}
	request, err := chat.NewRequest(chat.NewUserMessage(chat.NewTextPart("input")))
	if err != nil {
		t.Fatal(err)
	}
	if response, err := model.Call(t.Context(), request); response != nil || !errors.Is(err, chat.ErrNilStream) {
		t.Fatalf("nil stream model = %v, %v", response, err)
	}
}

func TestCollectClassifiesFailureWithTheAdmittedGeneration(t *testing.T) {
	refused := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("refused")}
	terminal := &chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewTextDelta("known")}, FinishReason: chat.FinishReasonStop, Metadata: &chat.ResponseMetadata{Usage: &chat.Usage{OutputTokens: 5}}}
	partial := &chat.ResponseDelta{Parts: []chat.PartDelta{chat.NewTextDelta("part")}}
	for _, tt := range []struct {
		name             string
		first, last      *chat.ResponseDelta
		failure, wantErr error
		kind             invocation.FailureKind
		complete         bool
	}{
		{"before dispatch", nil, nil, refused, refused, invocation.FailureNotExecuted, false},
		{"after partial output", partial, nil, refused, refused, invocation.FailureUnknown, false},
		{"after completion", terminal, nil, refused, refused, invocation.FailureUnknown, true},
		{"nil trailing frame", terminal, nil, nil, chat.ErrInvalidResponse, invocation.FailureUnknown, true},
		{"trailing output", terminal, partial, nil, chat.ErrInvalidResponse, invocation.FailureUnknown, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			response, err := chat.Collect(func(yield func(*chat.ResponseDelta, error) bool) {
				if tt.first != nil && !yield(tt.first, nil) {
					return
				}
				yield(tt.last, tt.failure)
			})
			if !errors.Is(err, tt.wantErr) || invocation.ClassifyFailure(err) != tt.kind {
				t.Errorf("failure = %v, kind = %v", err, invocation.ClassifyFailure(err))
			}
			if tt.complete {
				if response == nil || response.Text() != "known" || response.Metadata.Usage.OutputTokens != 5 {
					t.Fatalf("lost terminal generation: %+v", response)
				}
			} else if response != nil {
				t.Fatalf("promoted an incomplete generation: %+v", response)
			}
		})
	}
}
