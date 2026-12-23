package interaction

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
)

func meteredResponse(model string, usage *chat.Usage) *chat.Response {
	response := finalResponse("answer")
	response.Metadata = &chat.ResponseMetadata{Model: model, Usage: usage}
	return response
}

func TestAResolutionKeepsTheUsageItsUnknownCallObserved(t *testing.T) {
	type resolution func(run.Program[Input, Output], run.EffectRequest) run.Settlement
	failed := func(class run.FailureClassification) resolution {
		return func(run.Program[Input, Output], run.EffectRequest) run.Settlement {
			return must(run.NewFailedSettlement(class.Failure("investigated"), run.Payload{}))
		}
	}
	answered := func(response *chat.Response) resolution {
		return func(program run.Program[Input, Output], request run.EffectRequest) run.Settlement {
			return must(SettleModelResult(program, request, response))
		}
	}
	observed := meteredResponse("reported", &chat.Usage{InputTokens: 7})
	unmetered := meteredResponse("reported", nil)
	verified := meteredResponse("verified", &chat.Usage{InputTokens: 9})
	for _, row := range []struct {
		name     string
		observed *chat.Response
		resolve  resolution
		charged  *chat.Response
	}{
		{"failure without evidence", observed, failed(FailureModelFailed), observed},
		{"failure after unmetered work", unmetered, failed(FailureModelFailed), unmetered},
		{"answer without usage", observed, answered(finalResponse("answer")), observed},
		{"answer with its own usage", observed, answered(verified), verified},
		{"call that never ran", nil, failed(FailureModelNotExecuted), nil},
	} {
		t.Run(row.name, func(t *testing.T) {
			runtime := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore()})
			program := compileTest(t, runtime, Config{Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
				return row.observed, errors.New("acknowledgment lost")
			}))})
			handle := startInteraction(t, runtime, program)
			request := awaitUnknownModel(t, runtime, handle.ID())
			if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), row.resolve(program, request)); err != nil {
				t.Fatal(err)
			}
			must(handle.Await(t.Context()))
			var want []UsageEntry
			if row.charged != nil {
				want = []UsageEntry{{EffectID: request.ID(), Receipt: metering.GenerationReceipt(request.ID().String(), row.charged)}}
			}
			history := must(ProjectHistory(must(runtime.History(t.Context(), handle.ID())), program.Ref()))
			if got := must(history.UsageEntries()); !slices.Equal(got, want) {
				t.Fatalf("usage = %+v, want %+v", got, want)
			}
		})
	}
}

func TestUsageCountsEachReceiptOnceAndRefusesContradictions(t *testing.T) {
	for _, row := range []struct {
		name   string
		report func(sequence uint64, generation metering.Receipt) metering.Receipt
		want   []string
	}{
		{"its own generation again", func(_ uint64, generation metering.Receipt) metering.Receipt {
			return generation
		}, []string{"1 generation", "2 generation"}},
		{"one receipt from both calls", func(uint64, metering.Receipt) metering.Receipt {
			return metering.Receipt{ID: "shared", Source: metering.Decision}
		}, []string{"1 generation", "1 decision", "2 generation"}},
		{"different counts for one receipt", func(sequence uint64, _ metering.Receipt) metering.Receipt {
			return metering.Receipt{ID: "shared", Source: metering.Decision, Counts: metering.Counts{Input: metering.Reported(int64(sequence))}}
		}, nil},
		{"a summary with the identity of a generation", func(_ uint64, generation metering.Receipt) metering.Receipt {
			generation.Source = metering.Summary
			return generation
		}, nil},
		{"different counts for a generation", func(_ uint64, generation metering.Receipt) metering.Receipt {
			generation.Counts.Input = metering.Reported(19)
			return generation
		}, nil},
	} {
		t.Run(row.name, func(t *testing.T) {
			runtime := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore()})
			echo := scriptTool{name: "echo", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
				return tool.Result{Output: tool.NewTextOutput("done")}, nil
			}}
			program := compileTest(t, runtime, Config{Tools: toolSetTest(t, echo), Model: CallModel(chat.ModelFunc(func(ctx context.Context, _ *chat.Request) (*chat.Response, error) {
				current, _ := ModelInvocationFromContext(ctx)
				sequence := current.Intent().Sequence
				response := finalResponse("done")
				if sequence == 1 {
					response = callResponse(requested("echo", "call"))
				}
				generation := metering.GenerationReceipt(current.Effect.ID().String(), response)
				return response, metering.FromContext(ctx).Record(row.report(sequence, generation))
			}))})
			handle := startInteraction(t, runtime, program)
			awaitOutput(t, handle)
			history := must(ProjectHistory(must(runtime.History(t.Context(), handle.ID())), program.Ref()))
			calls := history.ModelCalls()
			if len(calls) != 2 || len(history.SettledResults()) != 1 {
				t.Fatalf("usage evidence changed the calls: %+v", calls)
			}
			entries, err := history.UsageEntries()
			if row.want == nil {
				if !errors.Is(err, ErrInvalidProtocol) || entries != nil {
					t.Fatalf("contradictory receipts were charged: %+v, %v", entries, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got := make([]string, len(entries))
			for index, entry := range entries {
				sequence := 1 + slices.IndexFunc(calls, func(call ModelCall) bool { return call.EffectID == entry.EffectID })
				got[index] = fmt.Sprintf("%d %s", sequence, entry.Receipt.Source)
			}
			if !slices.Equal(got, row.want) {
				t.Fatalf("usage = %v, want %v", got, row.want)
			}
		})
	}
}
