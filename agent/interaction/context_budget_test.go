package interaction

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestSteeringDuringBudgetCheckCannotDispatchAnUncountedRequest(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), interactionTestTimeout)
	defer cancel()
	counting := make(chan struct{})
	resume := make(chan struct{}, 1)
	defer close(resume)
	var counts, calls atomic.Int32
	counter := requestCounterFunc(func(ctx context.Context, request *chat.Request) (int64, error) {
		if counts.Add(1) == 1 {
			close(counting)
			select {
			case <-resume:
			case <-ctx.Done():
				return 0, ctx.Err()
			}
		}
		return int64(len(request.Messages)), nil
	})
	budget := mustValue(chat.NewRequestBudget(chat.RequestBudgetConfig{Counter: counter, ContextTokens: 2, OutputReserve: 1}))
	preparer := mustValue(NewBudgetedContext(BudgetedContextConfig{Budget: budget}))
	runtime := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore(), CheckpointInterval: 1})
	program := compileTest(t, runtime, Config{
		Revision: "budget", ContextPreparer: preparer, MaxModelCalls: run.NewQuota(1),
		Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			calls.Add(1)
			return finalResponse("sent"), nil
		})),
	})
	handle := startInteraction(t, runtime, program)
	select {
	case <-counting:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := handle.DeliverSignals(ctx, steer(t, "correction")); err != nil {
		t.Fatal(err)
	}
	resume <- struct{}{}
	result := mustValue(handle.Await(ctx))
	failure, _ := result.Termination().Failure()
	if failure.Code() != FailureContextRejected.Code() || calls.Load() != 0 || counts.Load() != 2 {
		t.Fatalf("status = %s, failure = %s, model calls = %d, counts = %d", result.Termination().Status(), failure.Code(), calls.Load(), counts.Load())
	}
}

type requestCounterFunc func(context.Context, *chat.Request) (int64, error)

func (r requestCounterFunc) CountInputTokens(ctx context.Context, request *chat.Request) (int64, error) {
	return r(ctx, request)
}

func TestBudgetedContextCountsTheSameToolOfferingBeforeAndAfterReduction(t *testing.T) {
	var counted int
	counter := requestCounterFunc(func(_ context.Context, request *chat.Request) (int64, error) {
		counted++
		if request.Tools[0].Name != "lookup" || request.Options.OutputFormat.Type != chat.OutputFormatJSON || request.Messages[0].Role != chat.RoleSystem {
			t.Fatalf("counter lost request facts: %+v", request)
		}
		return int64(30*len(request.Messages) + 20*len(request.Tools)), nil
	})
	budget := mustValue(chat.NewRequestBudget(chat.RequestBudgetConfig{Counter: counter, ContextTokens: 120, OutputReserve: 10}))
	request := &chat.Request{
		Messages: []chat.Message{
			chat.NewSystemMessage("system rule"),
			chat.NewUserMessage(chat.NewTextPart("old context")),
			chat.NewUserMessage(chat.NewTextPart("current question")),
		},
		Tools:   []tool.Definition{{Name: "lookup", Description: "Look up a record", InputSchema: []byte(`{"type":"object"}`)}},
		Options: chat.Options{MaxOutputTokens: new(int64(20)), OutputFormat: &chat.OutputFormat{Type: chat.OutputFormatJSON}},
	}
	preparer := mustValue(NewBudgetedContext(BudgetedContextConfig{
		Budget: budget,
		Reducer: contextPreparerFunc(func(_ context.Context, _ ContextInvocation, input *chat.Request) ([]chat.Message, error) {
			return []chat.Message{input.Messages[0], input.Messages[2]}, nil
		}),
	}))
	if messages, err := preparer.PrepareContext(t.Context(), ContextInvocation{}, request); err != nil || len(messages) != 2 || counted != 2 || len(request.Messages) != 3 {
		t.Fatalf("reduced messages=%v counted=%d error=%v", messages, counted, err)
	}
	withoutReducer := mustValue(NewBudgetedContext(BudgetedContextConfig{Budget: budget}))
	if _, err := withoutReducer.PrepareContext(t.Context(), ContextInvocation{}, request); !errors.Is(err, chat.ErrContextLimit) {
		t.Fatalf("oversized request was admitted: %v", err)
	}
	action := chat.NewAssistantMessage()
	if err := action.Metadata.Set("provider/server_tools", []string{"search"}); err != nil {
		t.Fatal(err)
	}
	request.Messages[1] = action
	if _, err := preparer.PrepareContext(t.Context(), ContextInvocation{}, request); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("reducer removed a native action: %v", err)
	}
}
