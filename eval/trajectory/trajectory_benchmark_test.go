package trajectory_test

import (
	"context"
	"fmt"
	"runtime"
	"testing"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/eval/trajectory"
)

func recordWeatherRounds(b *testing.B, rounds int, retained bool) trajectory.Config {
	b.Helper()
	calls := 0
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		calls++
		message, finish := chat.NewAssistantMessage(chat.NewTextPart("sunny")), chat.FinishReasonStop
		if calls <= rounds {
			message = chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: fmt.Sprintf("call-%d", calls), Name: "weather", Arguments: `{"city":"Paris"}`}))
			finish = chat.FinishReasonToolCalls
		}
		return &chat.Response{Message: &message, FinishReason: finish}, nil
	})
	tools, err := interaction.NewToolSet(interaction.ToolSetConfig{Entries: []interaction.ToolEntry{{Tool: tool.Tool(fixtureWeatherTool{})}}})
	if err != nil {
		b.Fatal(err)
	}
	owner := newRuntime(b, run.NewMemoryStore())
	program, err := interaction.Compile(owner.Build(), interaction.Config{
		Name: "test.rounds", Description: "Ask for the weather in every round.", Model: interaction.CallModel(model), Tools: tools,
	})
	if err != nil {
		b.Fatal(err)
	}
	handle, err := owner.Start(b.Context(), program, run.StartRequest[interaction.Input]{
		ID: run.StartID{Scope: "trajectory", Key: "rounds"}, Input: interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("weather?"))}},
	})
	if err != nil {
		b.Fatal(err)
	}
	if _, err = handle.Await(b.Context()); err != nil {
		b.Fatal(err)
	}
	log, err := owner.History(b.Context(), handle.ID())
	if err != nil {
		b.Fatal(err)
	}
	if retained {
		b.Cleanup(func() { runtime.KeepAlive(program) })
	}
	return trajectory.Config{Log: log, Coverage: &trajectory.Coverage{Interactions: []run.ProgramRef{program.Ref()}}}
}

func BenchmarkNew(b *testing.B) {
	for _, rounds := range []int{1, 16} {
		for _, retained := range []bool{true, false} {
			b.Run(fmt.Sprintf("rounds_%d/program_retained_%t", rounds, retained), func(b *testing.B) {
				config := recordWeatherRounds(b, rounds, retained)
				b.ReportAllocs()
				for b.Loop() {
					b.StopTimer()
					runtime.GC()
					b.StartTimer()
					recorded, err := trajectory.New(config)
					if err != nil || len(recorded.ToolCalls()) != rounds {
						b.Fatalf("projected %d of %d calls: %v", len(recorded.ToolCalls()), rounds, err)
					}
				}
			})
		}
	}
}
