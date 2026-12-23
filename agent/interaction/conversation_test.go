package interaction

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func outline(messages []chat.Message) []string {
	var lines []string
	for _, message := range messages {
		for _, part := range message.Parts {
			switch {
			case part.ToolCall != nil:
				lines = append(lines, fmt.Sprintf("%s calls %s", message.Role, part.ToolCall.ID))
			case part.ToolResult != nil && part.ToolResult.IsError:
				lines = append(lines, fmt.Sprintf("%s refuses %s", message.Role, part.ToolResult.ID))
			case part.ToolResult != nil:
				lines = append(lines, fmt.Sprintf("%s answers %s", message.Role, part.ToolResult.ID))
			default:
				lines = append(lines, fmt.Sprintf("%s: %s", message.Role, part.Text))
			}
		}
	}
	return lines
}

func TestConversationIsWhatTheModelReadAndAnswered(t *testing.T) {
	running, steered := make(chan struct{}, 2), make(chan struct{})
	echo := scriptTool{name: "echo", invoke: func(ctx context.Context, input tool.Invocation) (tool.Result, error) {
		running <- struct{}{}
		select {
		case <-steered:
			return tool.Result{Output: tool.NewTextOutput(requestedCall(input))}, nil
		case <-ctx.Done():
			return tool.Result{}, ctx.Err()
		}
	}}
	publish := scriptTool{name: "publish", direct: true, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		return tool.Result{Output: tool.NewTextOutput("published")}, nil
	}}
	truncated := callResponse(requested("echo", "truncated"))
	truncated.FinishReason = chat.FinishReasonLength
	replies := []*chat.Response{
		callResponse(requested("echo", "beside"), requested("absent", "unknown")),
		truncated,
		callResponse(requested("echo", "first"), requested("echo", "second")),
		callResponse(requested("publish", "report")),
		finalResponse("draft"),
		finalResponse("done"),
	}
	var exchanged []chat.Message
	runtime := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore()})
	program := compileTest(t, runtime, Config{
		Tools: toolSetTest(t, echo, publish), Revision: "refuse the report and the draft",
		Model: CallModel(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
			reply := replies[0]
			replies = replies[1:]
			exchanged = append(request.Messages, *reply.Message)
			return reply, nil
		})),
		CompletionValidator: func(candidate CompletionCandidate) (CompletionDecision, error) {
			if output := candidate.Output(); output.ModelResponse == nil || output.ModelResponse.Text() == "draft" {
				return RejectCompletion("finish the answer")
			}
			return AcceptCompletion(), nil
		},
	})
	handle := startInteraction(t, runtime, program)
	<-running
	must(handle.DeliverSignals(t.Context(), steer(t, "guidance")))
	close(steered)
	awaitOutput(t, handle)

	log, input := must(runtime.History(t.Context(), handle.ID())), testInput().Messages
	history := must(ProjectHistory(log, program.Ref()))
	got, want := history.Conversation(handle.ID()), exchanged[len(input):]
	if !must(run.EncodePayload(got)).Equal(must(run.EncodePayload(want))) {
		t.Fatalf("conversation = %q\nmodel read and answered %q", outline(got), outline(want))
	}
	var settled []string
	for _, round := range history.SettledResults() {
		for _, entry := range round.Entries() {
			settled = append(settled, fmt.Sprintf("%d/%d %s %s, started %t", round.ModelCallSequence(), entry.ToolCallIndex, entry.Call.ID, entry.Disposition, entry.Reference.Valid()))
		}
	}
	if want := []string{
		"1/0 beside rejected, started false",
		"1/1 unknown rejected, started false",
		"2/0 truncated rejected, started false",
		"3/0 first succeeded, started true",
		"3/1 second succeeded, started true",
		"4/0 report succeeded, started true",
	}; !slices.Equal(settled, want) {
		t.Fatalf("settled calls = %q, want %q", settled, want)
	}
	if calls := history.ToolCalls(); len(calls) != 3 {
		t.Fatalf("a call the interaction rejected acquired a Tool Effect: %+v", calls)
	}
	for length := 2; length <= len(log.Entries); length++ {
		added := must(ProjectHistory(run.Log{Root: log.Root, Entries: log.Entries[:length]}, program.Ref())).Conversation(handle.ID())
		if err := (Input{Messages: slices.Concat(input, added, input)}).Validate(); err != nil {
			t.Fatalf("no conversation can continue after %q: %v", outline(added), err)
		}
	}

	got[0].Parts[0].ToolCall.Name = "edited"
	if again := history.Conversation(handle.ID()); !must(run.EncodePayload(again)).Equal(must(run.EncodePayload(want))) {
		t.Fatalf("a caller changed the projection: %q", outline(again))
	}
}

func TestConversationAnswersEveryCallHoweverTheProcessEnds(t *testing.T) {
	const lost, refused = "tool call has no recorded result; it may have taken effect", "tool call was not executed"
	for _, row := range []struct {
		name   string
		config func(ToolSet) Config
		direct bool
		block  string
		want   []string
	}{
		{"canceled during a round", func(tools ToolSet) Config { return Config{Tools: tools} }, false, "second", []string{"first", lost, refused}},
		{"model call limit", func(tools ToolSet) Config { return Config{Tools: tools, MaxModelCalls: run.NewQuota(1)} }, false, "", []string{"first", "second", "third"}},
		{"direct results", func(tools ToolSet) Config { return Config{Tools: tools} }, true, "", []string{"first", "second", "third"}},
	} {
		t.Run(row.name, func(t *testing.T) {
			blocked := make(chan struct{})
			echo := scriptTool{name: "echo", direct: row.direct, invoke: func(ctx context.Context, input tool.Invocation) (tool.Result, error) {
				if requestedCall(input) == row.block {
					close(blocked)
					<-ctx.Done()
					return tool.Result{}, ctx.Err()
				}
				return tool.Result{Output: tool.NewTextOutput(requestedCall(input))}, nil
			}}
			runtime := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore()})
			config := row.config(toolSetTest(t, echo))
			config.Model = CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
				return callResponse(requested("echo", "first"), requested("echo", "second"), requested("echo", "third")), nil
			}))
			program := compileTest(t, runtime, config)
			handle := startInteraction(t, runtime, program)
			if row.block != "" {
				<-blocked
				if err := handle.Cancel(t.Context(), run.Cancellation{Target: handle.ID(), Reason: "the user left"}); err != nil {
					t.Fatal(err)
				}
			}
			must(handle.Await(t.Context()))
			added := must(ProjectHistory(must(runtime.History(t.Context(), handle.ID())), program.Ref())).Conversation(handle.ID())
			var results []string
			for _, part := range added[len(added)-1].Parts {
				text, _ := part.ToolResult.Output.Text()
				if part.ToolResult.IsError != (text == lost || text == refused) {
					t.Errorf("%q is_error=%t", text, part.ToolResult.IsError)
				}
				results = append(results, text)
			}
			if len(added) != 2 || !slices.Equal(results, row.want) {
				t.Fatalf("conversation = %q with results %q, want %q", outline(added), results, row.want)
			}
		})
	}
}
