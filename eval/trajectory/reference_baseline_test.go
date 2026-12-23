package trajectory_test

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/coordination"
	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/eval"
	"github.com/Tangerg/scope/eval/trajectory"
	"github.com/Tangerg/scope/jsonschema"
)

func TestReferenceBaselineAndResourceLimitsRemainIndependentAssertions(t *testing.T) {
	baseline := runTrajectory(t)
	changed := runTrajectoryInput(t, fixtureInput{Value: "changed"})
	for _, test := range []struct {
		name   string
		actual trajectory.Trajectory
		want   eval.Verdict
	}{{"same", baseline, eval.VerdictPass}, {"changed", changed, eval.VerdictFail}} {
		t.Run(test.name, func(t *testing.T) {
			usage, err := test.actual.TreeUsage()
			if err != nil {
				t.Fatal(err)
			}
			report, err := (trajectory.Evaluator{OutputProjection: rawOutputProjection}).Evaluate(t.Context(), trajectory.Sample{Actual: test.actual, Expected: trajectory.Expectation{Status: run.StatusCompleted, Baseline: &baseline, Limits: trajectory.Limits{CommittedSteps: &usage.CommittedSteps, PreparedEffects: &usage.PreparedEffects, AcceptedMessages: &usage.AcceptedMessages, Elapsed: new(time.Hour)}}})
			if err != nil || report.Verdict() != test.want {
				t.Fatalf("comparison=%v error=%v", report, err)
			}
		})
	}
	config := trajectoryConfig(t, baseline)
	config.Coverage = nil
	unknown, err := trajectory.New(config)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (trajectory.Evaluator{OutputProjection: rawOutputProjection}).Evaluate(t.Context(), trajectory.Sample{Actual: baseline, Expected: trajectory.Expectation{Status: run.StatusCompleted, Baseline: &unknown}}); !errors.Is(err, trajectory.ErrIncompleteRecording) {
		t.Fatal("baseline without coverage produced a comparison", err)
	}
	if _, err := baseline.BehaviorDigest(nil); !errors.Is(err, trajectory.ErrInvalidSample) {
		t.Fatal("missing output projection admitted", err)
	}
	if baseline.RootProcessID() != config.Log.Root {
		t.Fatal("root identity has another owner")
	}
}

func TestStatusToolMismatchAndMissingEvidenceDoNotProduceFalsePasses(t *testing.T) {
	actual := coveredInteraction(t)
	for _, expected := range []trajectory.Expectation{
		{Status: run.StatusFailed},
		{Status: run.StatusCompleted, Tools: &trajectory.ToolSequence{}},
		{Status: run.StatusCompleted, Tools: &trajectory.ToolSequence{Calls: []trajectory.ToolExpectation{{Name: "different"}}}},
		{Status: run.StatusCompleted, Limits: trajectory.Limits{Elapsed: new(time.Duration(0))}},
	} {
		report, err := (trajectory.Evaluator{}).Evaluate(t.Context(), trajectory.Sample{Actual: actual, Expected: expected})
		if err != nil || report.Verdict() != eval.VerdictFail {
			t.Fatal("regression became a pass", report, err)
		}
	}
	invalid := trajectory.Sample{Expected: trajectory.Expectation{Status: run.StatusCompleted}}
	if _, err := (trajectory.Evaluator{}).Evaluate(t.Context(), invalid); !errors.Is(err, trajectory.ErrInvalidSample) {
		t.Fatal("absent log admitted", err)
	}
	invalid = trajectory.Sample{Actual: actual}
	if _, err := (trajectory.Evaluator{}).Evaluate(t.Context(), invalid); !errors.Is(err, trajectory.ErrInvalidSample) {
		t.Fatal("absent expectation admitted", err)
	}
	if _, err := jsonv2.Marshal(trajectory.Trajectory{}); !errors.Is(err, trajectory.ErrInvalidTrajectory) {
		t.Fatal("zero trajectory serialized", err)
	}
	if _, err := (trajectory.Trajectory{}).TreeUsage(); !errors.Is(err, trajectory.ErrInvalidTrajectory) {
		t.Fatal("missing log proved usage", err)
	}
	if _, err := (trajectory.Trajectory{}).Log(); !errors.Is(err, trajectory.ErrInvalidTrajectory) {
		t.Fatal("missing log exported evidence", err)
	}
	if _, err := (trajectory.Trajectory{}).BehaviorDigest(rawOutputProjection); !errors.Is(err, trajectory.ErrInvalidTrajectory) {
		t.Fatal("missing log produced behavior", err)
	}
}

func TestMalformedModelArgumentsRemainDurableRejectionEvidence(t *testing.T) {
	var calls atomic.Uint32
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		if calls.Add(1) == 1 {
			message := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "bad-arguments", Name: "weather", Arguments: `{"city":`}))
			return &chat.Response{Message: &message, FinishReason: chat.FinishReasonToolCalls}, nil
		}
		return completedResponse("repair arguments", &chat.Usage{}), nil
	})
	handle, runtime, _ := startInteraction(t, model, []tool.Tool{fixtureWeatherTool{}}, run.NewMemoryStore())
	if _, awaitErr := handle.Await(t.Context()); awaitErr != nil {
		t.Fatal(awaitErr)
	}
	actual := captureInteraction(t, runtime, handle.ID())
	if observed := actual.ToolCalls(); len(observed) != 0 {
		t.Fatalf("rejected model arguments invented a dispatched tool: %+v", observed)
	}
	models := actual.ModelCalls()
	if len(models) != 2 || models[0].Settlement.Response.Message.Parts[0].ToolCall.Arguments != `{"city":` {
		t.Fatalf("rejected decision evidence lost: %+v", models)
	}
	report, err := (trajectory.Evaluator{}).Evaluate(t.Context(), trajectory.Sample{Actual: actual, Expected: trajectory.Expectation{Status: run.StatusCompleted, Tools: &trajectory.ToolSequence{}}})
	if err != nil || report.Verdict() != eval.VerdictPass {
		t.Fatal(report, err)
	}
	if _, err := actual.BehaviorDigest(semanticInteractionOutput); !errors.Is(err, trajectory.ErrInvalidTrajectory) {
		t.Fatal("malformed arguments acquired fabricated JSON meaning", err)
	}
}

func TestControlAndFailureEvidenceSurvivesBehaviorProjection(t *testing.T) {
	runtime := newRuntime(t, run.NewMemoryStore())
	schema, err := jsonschema.For[string]()
	if err != nil {
		t.Fatal(err)
	}
	program, err := coordination.CompileInputGate[string, run.Payload](runtime.Build(), coordination.InputGateConfig{Name: "test.control", Description: "Wait for explicit input", AnswerSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	handle, err := runtime.Start(t.Context(), program, run.StartRequest[string]{ID: run.StartID{Scope: "trajectory", Key: "control"}, Input: "question"})
	if err != nil {
		t.Fatal(err)
	}
	var wait run.WaitKey
	for entry, err := range runtime.Follow(t.Context(), handle.ID(), 0) {
		if err != nil {
			t.Fatal(err)
		}
		if step, ok := entry.Record.(run.Stepped); ok && len(step.Transition.Waits()) != 0 {
			wait = step.Transition.Waits()[0].Key
			break
		}
	}
	if pauseErr := handle.Pause(t.Context(), "hold answer"); pauseErr != nil {
		t.Fatal(pauseErr)
	}
	if resumeErr := handle.Resume(t.Context()); resumeErr != nil {
		t.Fatal(resumeErr)
	}
	if answerErr := handle.Answer(t.Context(), wait.ID(handle.ID()), "answer"); answerErr != nil {
		t.Fatal(answerErr)
	}
	if _, awaitErr := handle.Await(t.Context()); awaitErr != nil {
		t.Fatal(awaitErr)
	}
	history, err := runtime.History(t.Context(), handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	actual, err := trajectory.New(trajectory.Config{Log: history, Coverage: &trajectory.Coverage{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, digestErr := actual.BehaviorDigest(func(run.Payload) (json.RawMessage, error) { return json.RawMessage(`"answered"`), nil }); digestErr != nil {
		t.Fatal(digestErr)
	}
	stage, err := workflow.Transform("fail", func(string) (string, error) { return "", errors.New("known execution failure") })
	if err != nil {
		t.Fatal(err)
	}
	failing, err := workflow.Compile[string, string](runtime.Build(), workflow.Config{Name: "test.failure", Description: "Fail deterministically", Revision: "failure", Stages: []workflow.Stage{stage}})
	if err != nil {
		t.Fatal(err)
	}
	failed, err := runtime.Start(t.Context(), failing, run.StartRequest[string]{ID: run.StartID{Scope: "trajectory", Key: "failure"}, Input: "input"})
	if err != nil {
		t.Fatal(err)
	}
	if _, awaitErr := failed.Await(t.Context()); awaitErr != nil {
		t.Fatal(awaitErr)
	}
	failedHistory, err := runtime.History(t.Context(), failed.ID())
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := trajectory.New(trajectory.Config{Log: failedHistory, Coverage: &trajectory.Coverage{}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := recorded.BehaviorDigest(rawOutputProjection); err != nil {
		t.Fatal(err)
	}
}

func TestNestedDelegateBehaviorIgnoresProviderIdentityAndPublicationTime(t *testing.T) {
	collect := func(callID string) trajectory.Trajectory {
		runtime := newRuntime(t, run.NewMemoryStore())
		leaf, err := interaction.Compile(runtime.Build(), interaction.Config{Name: "test.leaf", Description: "Answer one delegated question", Model: interaction.CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			response := completedResponse("leaf answer", &chat.Usage{InputTokens: 2})
			response.Metadata.ID = callID
			return response, nil
		}))})
		if err != nil {
			t.Fatal(err)
		}
		prepare, err := workflow.Transform("prepare", func(struct{}) (interaction.Input, error) {
			return interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("leaf question"))}}, nil
		})
		if err != nil {
			t.Fatal(err)
		}
		call, err := workflow.Call("leaf", run.ChildBinding{Program: leaf.Erase()})
		if err != nil {
			t.Fatal(err)
		}
		finish, err := workflow.Transform("text", func(value interaction.Output) (string, error) {
			return value.ModelResponse.Text(), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		composite, err := workflow.Compile[struct{}, string](runtime.Build(), workflow.Config{Name: "test.delegate", Description: "Adapt a delegated conversation", Revision: "adapt", Stages: []workflow.Stage{prepare, call, finish}})
		if err != nil {
			t.Fatal(err)
		}
		delegate, err := interaction.NewDelegate(interaction.DelegateConfig{Name: "delegate", Description: "Answer through a child", Child: run.ChildBinding{Program: composite.Erase()}})
		if err != nil {
			t.Fatal(err)
		}
		var requests atomic.Uint32
		model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			if requests.Add(1) == 1 {
				message := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: callID, Name: "delegate", Arguments: `{}`}))
				return &chat.Response{Message: &message, FinishReason: chat.FinishReasonToolCalls}, nil
			}
			return completedResponse("parent answer", &chat.Usage{}), nil
		})
		tools, err := interaction.NewToolSet(interaction.ToolSetConfig{Entries: []interaction.ToolEntry{{Delegate: delegate}}})
		if err != nil {
			t.Fatal(err)
		}
		program, err := interaction.Compile(runtime.Build(), interaction.Config{Name: "test.parent", Description: "Delegate then answer", Model: interaction.CallModel(model), Tools: tools})
		if err != nil {
			t.Fatal(err)
		}
		handle, err := runtime.Start(t.Context(), program, run.StartRequest[interaction.Input]{ID: run.StartID{Scope: "trajectory", Key: callID}, Input: interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("delegate"))}}})
		if err != nil {
			t.Fatal(err)
		}
		if _, awaitErr := handle.Await(t.Context()); awaitErr != nil {
			t.Fatal(awaitErr)
		}
		actual := captureInteraction(t, runtime, handle.ID())
		if len(actual.ModelCalls()) != 3 || len(actual.ToolCalls()) != 0 {
			t.Fatal("delegate gained a separate ordinary-tool lifecycle")
		}
		return actual
	}
	first, second := collect("provider-a"), collect("provider-b")
	before, err := first.BehaviorDigest(semanticInteractionOutput)
	if err != nil {
		t.Fatal(err)
	}
	after, err := second.BehaviorDigest(semanticInteractionOutput)
	if err != nil || before != after {
		t.Fatalf("provider identity changed nested behavior: %s %s %v", before, after, err)
	}
}

func TestCallOrderMatchesToolAssertionsAcrossDelegateIdentities(t *testing.T) {
	runtime := newRuntime(t, run.NewMemoryStore())
	tools, err := interaction.NewToolSet(interaction.ToolSetConfig{Entries: []interaction.ToolEntry{{Tool: fixtureWeatherTool{}}}})
	if err != nil {
		t.Fatal(err)
	}
	berlinChecked := make(chan struct{}, 1)
	worker := chat.ModelFunc(func(ctx context.Context, request *chat.Request) (*chat.Response, error) {
		city, checked := request.Messages[0].Text(), len(request.Messages) > 1
		if city == "Berlin" && checked {
			berlinChecked <- struct{}{}
		}
		if checked {
			return completedResponse("sunny", nil), nil
		}
		if city == "Paris" {
			select {
			case <-berlinChecked:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		model := fixtureInteractionClient{city: city}
		return model.Call(ctx, request)
	})
	leaf, err := interaction.Compile(runtime.Build(), interaction.Config{
		Name: "test.weather", Description: "Check one city.", Model: interaction.CallModel(worker), Tools: tools,
	})
	if err != nil {
		t.Fatal(err)
	}
	delegate, err := interaction.NewDelegate(interaction.DelegateConfig{
		Name: "delegate", Description: "Check the requested city.", Child: run.ChildBinding{Program: leaf.Erase()},
	})
	if err != nil {
		t.Fatal(err)
	}
	delegation, err := interaction.NewToolSet(interaction.ToolSetConfig{Entries: []interaction.ToolEntry{{Delegate: delegate}}})
	if err != nil {
		t.Fatal(err)
	}
	cities := []string{"Paris", "Berlin"}
	for _, ids := range [][]string{{"first", "second"}, {"second", "first"}} {
		var parts []chat.Part
		for i, city := range cities {
			args, encodeErr := jsonv2.Marshal(interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart(city))}})
			if encodeErr != nil {
				t.Fatal(encodeErr)
			}
			parts = append(parts, chat.NewToolCallPart(chat.ToolCall{ID: ids[i], Name: "delegate", Arguments: string(args)}))
		}
		parent := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
			if len(request.Messages) > 1 {
				return completedResponse("done", nil), nil
			}
			message := chat.NewAssistantMessage(parts...)
			return &chat.Response{Message: &message, FinishReason: chat.FinishReasonToolCalls}, nil
		})
		program, compileErr := interaction.Compile(runtime.Build(), interaction.Config{
			Name: "test.parent", Description: "Delegate in city order.", Model: interaction.CallModel(parent), Tools: delegation,
		})
		if compileErr != nil {
			t.Fatal(compileErr)
		}
		handle, startErr := runtime.Start(t.Context(), program, run.StartRequest[interaction.Input]{
			ID:    run.StartID{Scope: "trajectory", Key: ids[0]},
			Input: interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("weather"))}},
		})
		if startErr != nil {
			t.Fatal(startErr)
		}
		if _, awaitErr := handle.Await(t.Context()); awaitErr != nil {
			t.Fatal(awaitErr)
		}
		actual := captureInteraction(t, runtime, handle.ID())
		models, calls := actual.ModelCalls(), actual.ToolCalls()
		if len(models) != 6 || len(calls) != 2 {
			t.Fatalf("model calls = %d, tool calls = %d", len(models), len(calls))
		}
		usage, usageErr := actual.UsageReport()
		if usageErr != nil || len(usage.Entries) != len(models) {
			t.Fatalf("usage = %+v, %v", usage, usageErr)
		}
		for i, model := range models {
			if usage.Entries[i].EffectID != model.EffectID {
				t.Errorf("usage and model order disagree at %d for %v", i, ids)
			}
		}
		var sequence trajectory.ToolSequence
		for i, city := range cities {
			args := trajectory.ToolArguments(fmt.Sprintf(`{"city":%q}`, city))
			sequence.Calls = append(sequence.Calls, trajectory.ToolExpectation{Name: "weather", Arguments: &args})
			if got := models[2+2*i].Request.Messages[0].Text(); got != city {
				t.Errorf("provider IDs %v moved %s to position %d, want %s", ids, got, i, city)
			}
		}
		report, evalErr := (trajectory.Evaluator{}).Evaluate(t.Context(), trajectory.Sample{
			Actual: actual, Expected: trajectory.Expectation{Status: run.StatusCompleted, Tools: &sequence},
		})
		if evalErr != nil || report.Verdict() != eval.VerdictPass {
			t.Errorf("provider IDs %v moved the tool calls: %+v, %v", ids, calls, evalErr)
		}
	}
}
