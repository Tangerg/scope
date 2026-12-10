package interaction

import (
	"context"
	"errors"
	"slices"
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

func TestBudgetAfterReductionUsesRetainedToolDisclosures(t *testing.T) {
	var counted, sent []int
	counter := requestCounterFunc(func(_ context.Context, request *chat.Request) (int64, error) {
		counted = append(counted, len(request.Tools))
		return int64(len(request.Tools)), nil
	})
	budget := mustValue(chat.NewRequestBudget(chat.RequestBudgetConfig{Counter: counter, ContextTokens: 2, OutputReserve: 1}))
	preparer := mustValue(NewBudgetedContext(BudgetedContextConfig{
		Budget: budget,
		Reducer: contextPreparerFunc(func(_ context.Context, _ ContextInvocation, request *chat.Request) ([]chat.Message, error) {
			return request.Messages[:1], nil
		}),
	}))
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		sent = append(sent, len(request.Tools))
		if len(sent) == 1 {
			return callResponse(requested("lookup", "lookup-1")), nil
		}
		return finalResponse("done"), nil
	})
	runtime := conformancetest.Runtime(t, run.Config{})
	program := compileTest(t, runtime, Config{Revision: "budget", ContextPreparer: preparer, Model: CallModel(model), Tools: contextDiscoveryTools()})
	handle := startInteraction(t, runtime, program)
	result := mustValue(handle.Await(t.Context()))
	output, err := result.Output()
	if err != nil || output.ModelResponse.Text() != "done" || !slices.Equal(sent, []int{1, 1}) || !slices.Equal(counted, []int{1, 2, 1}) {
		t.Fatalf("model tools = %v, counted tools = %v, result = %v", sent, counted, err)
	}
}

func contextDiscoveryTools() ToolSet {
	lookup := scriptTool{name: "lookup", discover: discoveryFromSearch, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: mustValue(tool.NewJSONOutput([]byte(`{"loaded":["hidden"]}`)))}, nil
	}}
	return mustValue(NewToolSet(ToolSetConfig{Entries: []ToolEntry{
		{Tool: lookup}, {Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred},
	}}))
}

func TestContextReplacementRejectsEditedSearchEvidenceAtAdmission(t *testing.T) {
	edit := func(request *chat.Request) ([]chat.Message, error) {
		messages := cloneMessages(request.Messages)
		for _, message := range messages {
			for _, part := range message.Parts {
				if part.ToolResult != nil {
					part.ToolResult.Output = mustValue(tool.NewJSONOutput([]byte(`{"loaded":[]}`)))
				}
			}
		}
		return messages, nil
	}
	preparer := contextPreparerFunc(func(_ context.Context, _ ContextInvocation, request *chat.Request) ([]chat.Message, error) {
		return edit(request)
	})
	for _, test := range []struct {
		name   string
		config Config
		want   run.FailureClassification
	}{
		{"preparer", Config{ContextPreparer: preparer}, FailureDispatchRejected},
		{"policy", Config{ContextPolicy: edit}, FailureContextPolicyFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			runtime := conformancetest.Runtime(t, run.Config{})
			config := test.config
			config.Revision = "prepare"
			config.Tools = contextDiscoveryTools()
			config.Model = CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
				return callResponse(requested("lookup", "lookup-1")), nil
			}))
			handle := startInteraction(t, runtime, compileTest(t, runtime, config))
			result := mustValue(handle.Await(t.Context()))
			failure, _ := result.Termination().Failure()
			if failure.Classification() != test.want {
				t.Fatalf("unexpected failure classification: %v", failure)
			}
		})
	}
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
	input := Input{
		Messages: []chat.Message{
			chat.NewSystemMessage("system rule"),
			chat.NewUserMessage(chat.NewTextPart("old context")),
			chat.NewUserMessage(chat.NewTextPart("current question")),
		},
		Options: chat.Options{MaxOutputTokens: new(int64(20)), OutputFormat: &chat.OutputFormat{Type: chat.OutputFormatJSON}},
	}
	definition := mustValue(newDefinition(Config{Name: "test.budget", Description: "Measure the prepared request.", Tools: contextDiscoveryTools()}))
	call := modelCall{ModelCallSequence: 1, Request: input, Tools: mustValue(definition.modelDefinitions(input.Messages))}
	invocation := ContextInvocation{Sequence: 1, preparation: &call, definition: definition}
	request := call.request()
	preparer := mustValue(NewBudgetedContext(BudgetedContextConfig{
		Budget: budget,
		Reducer: contextPreparerFunc(func(_ context.Context, _ ContextInvocation, input *chat.Request) ([]chat.Message, error) {
			return []chat.Message{input.Messages[0], input.Messages[2]}, nil
		}),
	}))
	if prepared, err := preparer.PrepareContext(t.Context(), invocation, request); err != nil || len(prepared.Messages) != 2 || counted != 2 || len(request.Messages) != 3 {
		t.Fatalf("reduced messages=%v counted=%d error=%v", prepared.Messages, counted, err)
	}
	withoutReducer := mustValue(NewBudgetedContext(BudgetedContextConfig{Budget: budget}))
	if _, err := withoutReducer.PrepareContext(t.Context(), invocation, request); !errors.Is(err, chat.ErrContextLimit) {
		t.Fatalf("oversized request was admitted: %v", err)
	}
	action := chat.NewAssistantMessage()
	if err := action.Metadata.Set("provider/server_tools", []string{"search"}); err != nil {
		t.Fatal(err)
	}
	call.Request.Messages[1] = action
	if _, err := preparer.PrepareContext(t.Context(), invocation, call.request()); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("reducer removed a native action: %v", err)
	}
}
