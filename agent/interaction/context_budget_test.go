package interaction

import (
	"context"
	"errors"
	"slices"
	"strings"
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
	budget := must(chat.NewRequestBudget(chat.RequestBudgetConfig{Counter: counter, ContextTokens: 2, OutputReserve: 1}))
	preparer := must(NewBudgetedPreparer(BudgetedPreparerConfig{Budget: budget}))
	runtime := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore(), CheckpointInterval: 1})
	program := compileTest(t, runtime, Config{
		ContextPreparer: preparer, MaxModelCalls: run.NewQuota(1),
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
	result := must(handle.Await(ctx))
	failure, _ := result.Termination().Failure()
	if failure.Code() != FailureContextRejected.Code() || calls.Load() != 0 || counts.Load() != 2 {
		t.Fatalf("status = %s, failure = %s, model calls = %d, counts = %d", result.Termination().Status(), failure.Code(), calls.Load(), counts.Load())
	}
}

type requestCounterFunc func(context.Context, *chat.Request) (int64, error)

func (r requestCounterFunc) CountInputTokens(ctx context.Context, request *chat.Request) (int64, error) {
	return r(ctx, request)
}

func TestBudgetAcceptanceKeepsTheCheckedConversationOutsideTheResponseLimit(t *testing.T) {
	large := strings.Repeat("work", 16<<10)
	counter := requestCounterFunc(func(_ context.Context, request *chat.Request) (int64, error) {
		if len(request.Messages) != 2 || request.Messages[1].Text() != large {
			return 0, errors.New("missing policy input")
		}
		request.Messages[1] = chat.NewUserMessage(chat.NewTextPart("counter rewrite"))
		return int64(len(large)), nil
	})
	budget := must(chat.NewRequestBudget(chat.RequestBudgetConfig{
		Counter: counter, ContextTokens: int64(len(large)) + 1, OutputReserve: 1,
	}))
	runtime := conformancetest.Runtime(t, run.Config{CheckpointInterval: 1})
	program := compileTest(t, runtime, Config{
		Revision: "budget", MaxResponseBytes: 512,
		ContextPreparer: must(NewBudgetedPreparer(BudgetedPreparerConfig{Budget: budget})),
		ContextPolicy: func(request *chat.Request) ([]chat.Message, error) {
			return append(request.Messages, chat.NewUserMessage(chat.NewTextPart(large))), nil
		},
		Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
			if len(request.Messages) != 2 || request.Messages[1].Text() != large {
				return nil, errors.New("model did not receive the checked conversation")
			}
			return finalResponse("done"), nil
		})),
	})
	handle := startInteraction(t, runtime, program)
	if result := awaitOutput(t, handle); result.ModelResponse.Text() != "done" {
		t.Fatal("missing final answer")
	}
	history := must(runtime.History(t.Context(), handle.ID()))
	if err := runtime.VerifyRecovery(t.Context(), program, history); err != nil {
		t.Fatal(err)
	}
}

func TestBudgetAfterReductionUsesRetainedToolDisclosures(t *testing.T) {
	type observed struct {
		tools int
		model string
		last  string
	}
	observe := func(r *chat.Request) observed {
		return observed{tools: len(r.Tools), model: r.Options.Model, last: r.Messages[len(r.Messages)-1].Text()}
	}
	for _, test := range []struct {
		name    string
		request *Input
		want    observed
	}{
		{"retained", nil, observed{tools: 1, last: "work"}},
		{"call only", &Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("evidence"))}, Options: chat.Options{Model: "temporary"}}, observed{tools: 1, model: "temporary", last: "evidence"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			var counted, sent []observed
			counter := requestCounterFunc(func(_ context.Context, request *chat.Request) (int64, error) {
				counted = append(counted, observe(request))
				return int64(len(request.Tools)), nil
			})
			budget := must(chat.NewRequestBudget(chat.RequestBudgetConfig{Counter: counter, ContextTokens: 2, OutputReserve: 1}))
			preparer := must(NewBudgetedPreparer(BudgetedPreparerConfig{
				Budget: budget,
				Reducer: ContextPreparerFunc(func(_ context.Context, invocation ContextInvocation) (PreparedContext, error) {
					request := invocation.Request()
					return PreparedContext{Messages: request.Messages[:1], Request: test.request}, nil
				}),
			}))
			model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
				sent = append(sent, observe(request))
				if len(sent) == 1 {
					return callResponse(requested("lookup", "lookup-1")), nil
				}
				return finalResponse("done"), nil
			})
			runtime := conformancetest.Runtime(t, run.Config{})
			program := compileTest(t, runtime, Config{ContextPreparer: preparer, Model: CallModel(model), Tools: contextDiscoveryTools()})
			output := awaitOutput(t, startInteraction(t, runtime, program))
			want := []observed{{tools: 1, last: "work"}, test.want}
			if output.ModelResponse.Text() != "done" || !slices.Equal(sent, want) || len(counted) != 3 || counted[0] != want[0] || counted[1].tools != 2 || counted[2] != test.want {
				t.Fatalf("sent=%v counted=%v", sent, counted)
			}
		})
	}
}

func contextDiscoveryTools() ToolSet {
	lookup := scriptTool{name: "lookup", discover: discoveryFromSearch, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: must(tool.NewJSONOutput([]byte(`{"loaded":["hidden"]}`)))}, nil
	}}
	return must(NewToolSet(ToolSetConfig{Entries: []ToolEntry{
		{Tool: lookup}, {Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred},
	}}))
}

func TestCompactionMayRewriteWhatASearchReturnedButNotWhatItDisclosed(t *testing.T) {
	editing := func(edit func(*chat.ToolResult)) ContextPolicy {
		return func(request *chat.Request) ([]chat.Message, error) {
			messages := cloneMessages(request.Messages)
			for _, message := range messages {
				for _, part := range message.Parts {
					if part.ToolResult != nil {
						edit(part.ToolResult)
					}
				}
			}
			return messages, nil
		}
	}
	for _, place := range []struct {
		name    string
		config  func(ContextPolicy) Config
		refusal run.FailureClassification
	}{
		{"retained by a preparer", func(edit ContextPolicy) Config {
			return Config{ContextPreparer: ContextPreparerFunc(func(_ context.Context, invocation ContextInvocation) (PreparedContext, error) {
				messages, err := edit(invocation.Request())
				return PreparedContext{Messages: messages}, err
			})}
		}, FailureDispatchRejected},
		{"sent once by a preparer", func(edit ContextPolicy) Config {
			return Config{ContextPreparer: ContextPreparerFunc(func(_ context.Context, invocation ContextInvocation) (PreparedContext, error) {
				messages, err := edit(invocation.Request())
				return PreparedContext{Request: &Input{Messages: messages}}, err
			})}
		}, FailureDispatchRejected},
		{"retained by a policy", func(edit ContextPolicy) Config { return Config{Revision: "edit", ContextPolicy: edit} }, FailureContextPolicyFailed},
	} {
		t.Run(place.name, func(t *testing.T) {
			var offered int
			var read string
			begin := func(edit func(*chat.ToolResult)) (*run.Runtime, run.Program[Input, Output], *run.Handle[Output]) {
				runtime := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore()})
				config := place.config(editing(edit))
				config.Tools = contextDiscoveryTools()
				config.Model = CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
					last := request.Messages[len(request.Messages)-1]
					if last.Role != chat.RoleTool {
						return callResponse(requested("lookup", "lookup-1")), nil
					}
					offered = len(request.Tools)
					read, _ = last.Parts[0].ToolResult.Output.Text()
					return finalResponse("done"), nil
				}))
				program := compileTest(t, runtime, config)
				return runtime, program, startInteraction(t, runtime, program)
			}
			runtime, program, handle := begin(func(result *chat.ToolResult) { result.Output = tool.NewTextOutput("one tool found") })
			awaitOutput(t, handle)
			if offered != 2 || read != "one tool found" {
				t.Fatalf("the model read %q and was offered %d tools", read, offered)
			}
			if err := runtime.VerifyRecovery(t.Context(), program, must(runtime.History(t.Context(), handle.ID()))); err != nil {
				t.Fatal(err)
			}
			_, _, handle = begin(func(result *chat.ToolResult) { result.Discovery = &chat.ToolDiscoveryResult{} })
			failure, _ := must(handle.Await(t.Context())).Termination().Failure()
			if failure.Classification() != place.refusal {
				t.Fatalf("a changed disclosure ended with %v", failure)
			}
		})
	}
}

func TestBudgetedPreparerCountsTheSameToolOfferingBeforeAndAfterReduction(t *testing.T) {
	var counted int
	counter := requestCounterFunc(func(_ context.Context, request *chat.Request) (int64, error) {
		counted++
		if request.Tools[0].Name != "lookup" || request.Options.OutputFormat.Type != chat.OutputFormatJSON || request.Messages[0].Role != chat.RoleSystem {
			t.Fatalf("counter lost request facts: %+v", request)
		}
		request.Messages[0] = chat.NewUserMessage(chat.NewTextPart("counter rewrite"))
		request.Tools[0].Name = "other"
		return int64(30*len(request.Messages) + 20*len(request.Tools)), nil
	})
	budget := must(chat.NewRequestBudget(chat.RequestBudgetConfig{Counter: counter, ContextTokens: 120, OutputReserve: 10}))
	input := Input{
		Messages: []chat.Message{
			chat.NewSystemMessage("system rule"),
			chat.NewUserMessage(chat.NewTextPart("old context")),
			chat.NewUserMessage(chat.NewTextPart("current question")),
		},
		Options: chat.Options{MaxOutputTokens: new(int64(20)), OutputFormat: &chat.OutputFormat{Type: chat.OutputFormatJSON}},
	}
	definition := must(newDefinition(Config{Name: "test.budget", Description: "Measure the prepared request.", Tools: contextDiscoveryTools()}))
	call := modelRequest{sequence: 1, context: input}
	invocation := ContextInvocation{offered: &call, definition: definition}
	preparer := must(NewBudgetedPreparer(BudgetedPreparerConfig{
		Budget: budget,
		Reducer: ContextPreparerFunc(func(_ context.Context, invocation ContextInvocation) (PreparedContext, error) {
			input := invocation.Request()
			if input.Messages[0].Role != chat.RoleSystem || input.Tools[0].Name != "lookup" {
				t.Fatal("counter changed the request passed to the reducer")
			}
			return PreparedContext{Messages: []chat.Message{input.Messages[0], input.Messages[2]}}, nil
		}),
	}))
	if prepared, err := preparer.PrepareContext(t.Context(), invocation); err != nil || len(prepared.Messages) != 2 || counted != 2 || prepared.Messages[0].Role != chat.RoleSystem || len(call.context.Messages) != 3 {
		t.Fatalf("reduced messages=%v counted=%d error=%v", prepared.Messages, counted, err)
	}
	withoutReducer := must(NewBudgetedPreparer(BudgetedPreparerConfig{Budget: budget}))
	if _, err := withoutReducer.PrepareContext(t.Context(), invocation); !errors.Is(err, chat.ErrContextLimit) {
		t.Fatalf("oversized request was admitted: %v", err)
	}
	action := chat.NewAssistantMessage()
	if err := action.Metadata.Set("provider/server_tools", []string{"search"}); err != nil {
		t.Fatal(err)
	}
	call.context.Messages[1] = action
	if _, err := preparer.PrepareContext(t.Context(), invocation); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("reducer removed a native action: %v", err)
	}
}

func TestOnlyMeasuredOverflowCanTriggerReduction(t *testing.T) {
	lost := errors.New("count acknowledgement lost")
	for _, tc := range []struct {
		name           string
		cause          error
		afterReduction bool
	}{
		{name: "provider limit", cause: chat.ErrContextLimit},
		{name: "mixed provider error", cause: errors.Join(chat.ErrContextLimit, lost)},
		{name: "second measurement", cause: errors.Join(chat.ErrContextLimit, lost), afterReduction: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var counted, reduced int
			budget := must(chat.NewRequestBudget(chat.RequestBudgetConfig{
				ContextTokens: 3, OutputReserve: 1, Counter: requestCounterFunc(func(context.Context, *chat.Request) (int64, error) {
					counted++
					if tc.afterReduction && counted == 1 {
						return 3, nil
					}
					return 0, tc.cause
				}),
			}))
			reducer := ContextPreparerFunc(func(context.Context, ContextInvocation) (PreparedContext, error) {
				reduced++
				return PreparedContext{}, nil
			})
			preparer := must(NewBudgetedPreparer(BudgetedPreparerConfig{Budget: budget, Reducer: reducer}))
			config := Config{Name: "test.count", Description: "Require a completed measurement.", ContextPreparer: preparer}
			bound := dispatcher{definition: must(newDefinition(config)), contextPreparer: preparer}
			call := modelRequest{sequence: 1, context: testInput()}
			outcome, err := bound.prepareContext(t.Context(), run.EffectRequest{}, call)
			if !errors.Is(err, tc.cause) || outcome.Valid() {
				t.Fatalf("counter failure became a definite rejection: %v %v", err, outcome)
			}
			want := 0
			if tc.afterReduction {
				want = 1
			}
			if reduced != want || counted != want+1 {
				t.Fatalf("measurements=%d reductions=%d", counted, reduced)
			}
		})
	}
}
