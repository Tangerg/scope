package interaction

import (
	"context"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// echoRoundModel calls the echo Tool once and then answers.
func echoRoundModel() chat.Model {
	calls := 0
	return chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		calls++
		if calls == 1 {
			return callResponse(requested("echo", "first")), nil
		}
		return finalResponse("done"), nil
	})
}

func echoTools(t *testing.T) ToolSet {
	return toolSetTest(t, scriptTool{name: "echo", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput("echoed")}, nil
	}})
}

func TestPreparationTriggerSelectsWhichModelCallsArePrepared(t *testing.T) {
	type observation struct {
		sequence uint64
		tools    []string
	}
	var observed []observation
	var prepared []uint64
	trigger := func(sequence uint64, request *chat.Request) bool {
		names := make([]string, len(request.Tools))
		for index, definition := range request.Tools {
			names[index] = definition.Name
		}
		observed = append(observed, observation{sequence: sequence, tools: names})
		return sequence == 2
	}
	preparer := ContextPreparerFunc(func(_ context.Context, invocation ContextInvocation) (PreparedContext, error) {
		prepared = append(prepared, invocation.Sequence())
		return PreparedContext{}, nil
	})
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	program := compileTest(t, runtime, Config{Revision: "trigger", Tools: echoTools(t), ContextPreparer: preparer, PreparationTrigger: trigger, Model: CallModel(echoRoundModel())})
	handle := startInteraction(t, runtime, program)
	if output := awaitOutput(t, handle); output.ModelResponse.Text() != "done" {
		t.Fatalf("output = %+v", output)
	}
	if !slices.EqualFunc(observed, []observation{{1, []string{"echo"}}, {2, []string{"echo"}}}, func(a, b observation) bool {
		return a.sequence == b.sequence && slices.Equal(a.tools, b.tools)
	}) {
		t.Fatalf("trigger observed %+v, want each model call's sequence and request", observed)
	}
	var operations []operation
	for _, intent := range loggedIntents(mustValue(runtime.History(t.Context(), handle.ID()))) {
		operations = append(operations, mustValue(decodeEffect(intent.Effect.Payload())).operation())
	}
	if want := []operation{operationModelCall, operationToolCall, operationPrepare, operationModelCall}; !slices.Equal(operations, want) || !slices.Equal(prepared, []uint64{2}) {
		t.Fatalf("operations=%v prepared=%v, want only the selected call prepared", operations, prepared)
	}
}

func TestContextPolicyReadsTheRequestTheModelCallWouldSend(t *testing.T) {
	var seen [][]string
	policy := func(request *chat.Request) ([]chat.Message, error) {
		names := make([]string, len(request.Tools))
		for index, definition := range request.Tools {
			names[index] = definition.Name
		}
		seen = append(seen, names)
		return request.Messages, nil
	}
	runtime := conformancetest.Runtime(t, run.Config{})
	program := compileTest(t, runtime, Config{Revision: "policy", Tools: echoTools(t), ContextPolicy: policy, Model: CallModel(echoRoundModel())})
	awaitOutput(t, startInteraction(t, runtime, program))
	if len(seen) != 2 || !slices.Equal(seen[0], []string{"echo"}) || !slices.Equal(seen[1], []string{"echo"}) {
		t.Fatalf("ContextPolicy saw Tools %v, want the advertised definitions before each call", seen)
	}
}
