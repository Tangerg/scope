package interaction

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/invocation"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestTruncatedProposalIsRejectedAsOneAtomicRound(t *testing.T) {
	tools := toolSetTest(t, scriptTool{name: "write", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		t.Error("a truncated proposal executed external work")
		return tool.Result{}, errors.New("must not execute")
	}})
	definition := mustValue(newDefinition(Config{Name: "test.truncated", Description: "Reject incomplete proposals atomically.", Tools: tools}))
	models := 0
	dispatcher := mustValue(newDispatcher(definition, Config{Tools: tools, Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		models++
		if models == 1 {
			response := callResponse(requested("write", "first"), requested("write", "second"))
			response.Output.FinishReason = chat.FinishReasonLength
			return response, nil
		}
		parts := request.Messages[len(request.Messages)-1].Parts
		if len(parts) != 2 || parts[0].ToolResult == nil || parts[1].ToolResult == nil || !parts[0].ToolResult.IsError || !parts[1].ToolResult.IsError || parts[0].ToolResult.ID != "first" || parts[1].ToolResult.ID != "second" {
			return nil, errors.New("truncated proposal lost an ordered rejection")
		}
		return finalResponse("replanned"), nil
	}))}))
	result := conformancetest.Run(t, run.BindingConfig{Definition: definition, Dispatcher: dispatcher, Revision: "truncated-proposal"}, run.Config{}, mustValue(run.EncodePayload(testInput())))
	payload := mustValue(result.Output())
	if output := mustValue(payload.Decode[Output]()); output.ModelResponse.Text() != "replanned" || models != 2 {
		t.Fatal("truncated proposal did not resume through model feedback")
	}
}

func TestDefiniteModelFailureTerminatesWithoutAnotherModelCall(t *testing.T) {
	classifications := map[invocation.FailureKind]run.FailureClassification{invocation.FailureFailed: FailureModelFailed, invocation.FailureNotExecuted: FailureModelNotExecuted}
	for kind, want := range classifications {
		runtime := conformancetest.Runtime(t, run.Config{})
		calls := 0
		program := compileTest(t, runtime, Config{Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			calls++
			return nil, &invocation.Failure{Kind: kind, Cause: errors.New("definite provider rejection")}
		}))})
		result, err := startInteraction(t, runtime, program).Await(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		failure, ok := result.Termination().Failure()
		if !ok || failure.Classification() != want || calls != 1 {
			t.Fatalf("model failure=%+v calls=%d", failure, calls)
		}
	}
}

func TestUnadmittedToolArgumentsRejectTheWholeModelProposal(t *testing.T) {
	for _, invalid := range []chat.ToolCall{
		{ID: "wrong-shape", Name: "write", Arguments: `{"unexpected":true}`},
		{ID: "broken-json", Name: "write", Arguments: `{"partial":`},
	} {
		runtime := conformancetest.Runtime(t, run.Config{})
		models := 0
		program := compileTest(t, runtime, Config{Tools: toolSetTest(t, scriptTool{name: "write", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
			t.Error("valid prefix ran before admission of its sibling")
			return tool.Result{}, nil
		}}), Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
			models++
			if models == 1 {
				return callResponse(requested("write", "prefix"), invalid), nil
			}
			for _, part := range request.Messages[len(request.Messages)-1].Parts {
				if part.ToolResult == nil || !part.ToolResult.IsError {
					return nil, errors.New("proposal admission dropped a rejection")
				}
			}
			return finalResponse("rejected"), nil
		}))})
		if output := awaitOutput(t, startInteraction(t, runtime, program)); output.ModelCalls != 2 || output.ModelResponse.Text() != "rejected" {
			t.Fatal("invalid arguments did not produce bounded model correction")
		}
	}
}

func TestModelResponseBudgetAdmitsOnlyCanonicalBoundedSettlements(t *testing.T) {
	response := finalResponse(strings.Repeat("<>&\u2028\u2029", 20))
	encoded := mustValue((modelCallResult{Response: response}).settlement())
	for _, offset := range []int{-1, 0, 1} {
		limit := encoded.Payload().Size() + offset
		definition := mustValue(newDefinition(Config{Name: "test.response.boundary", Description: "Bound canonical settlement bytes.", MaxResponseBytes: limit}))
		settlement, err := definition.settleModelResponse(response, nil, nil)
		if offset < 0 {
			if !errors.Is(err, ErrModelResponseTooLarge) || settlement.Valid() {
				t.Fatal("oversized canonical outcome admitted", err)
			}
		} else if err != nil || string(settlement.Payload().JSON()) != string(encoded.Payload().JSON()) {
			t.Fatal("budget boundary changed outcome bytes", err)
		}
	}
	for _, result := range []modelCallResult{{}, {Response: &chat.Response{}}} {
		if _, err := result.settlement(); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatal("invalid model outcome was encoded", err)
		}
	}
}

func TestRefusedCallsLeadWithAReasonTheModelCanActOn(t *testing.T) {
	advertiser := scriptTool{name: "discover", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput("discovered")}, nil
	}, discover: func(tool.Output) (*chat.ToolDiscoveryResult, error) {
		return &chat.ToolDiscoveryResult{Loaded: []string{"hidden"}}, nil
	}}
	hidden := scriptTool{name: "hidden", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		t.Error("an unloaded Tool ran")
		return tool.Result{}, nil
	}}
	tools := mustValue(NewToolSet(ToolSetConfig{Entries: []ToolEntry{{Tool: hidden, Loading: chat.ToolLoadingDeferred}, {Tool: advertiser}}}))
	var refusals []string
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		if last := request.Messages[len(request.Messages)-1]; last.Role == chat.RoleTool {
			refusals = append(refusals, last.Parts[0].ToolResult.Output.Content[0].Text)
		}
		switch len(refusals) {
		case 0:
			return callResponse(requested("hidden", "early")), nil
		case 1:
			return callResponse(chat.ToolCall{ID: "malformed", Name: "discover", Arguments: `{"unexpected":true}`}), nil
		default:
			return finalResponse("done"), nil
		}
	})
	runtime := conformancetest.Runtime(t, run.Config{})
	awaitOutput(t, startInteraction(t, runtime, compileTest(t, runtime, Config{Tools: tools, Model: CallModel(model)})))
	want := []string{
		`tool "hidden" is not loaded; call "discover" first; no call in this batch ran`,
		`invalid arguments for "discover": `,
	}
	if len(refusals) != 2 || refusals[0] != want[0] || !strings.HasPrefix(refusals[1], want[1]) || strings.Contains(refusals[1], "jsonschema") {
		t.Fatalf("refusals = %q", refusals)
	}
}
