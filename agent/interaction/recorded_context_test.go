package interaction

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// receivedRequests is what the model was sent, by the Effect that sent it.
type receivedRequests struct {
	mu       sync.Mutex
	requests map[run.EffectID]run.Payload
}

func (r *receivedRequests) record(ctx context.Context, request *chat.Request) uint64 {
	current, _ := ModelInvocationFromContext(ctx)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.requests == nil {
		r.requests = make(map[run.EffectID]run.Payload)
	}
	r.requests[current.Effect.ID()] = mustValue(run.EncodePayload(request))
	return current.Intent().Sequence
}

func (r *receivedRequests) check(t *testing.T, program run.ProgramRef, log run.Log) {
	t.Helper()
	history := mustValue(ProjectHistory(log, program))
	calls := 0
	for _, intent := range loggedIntents(log) {
		request, isModel := history.ModelRequest(intent.ID)
		if !isModel {
			continue
		}
		calls++
		sent := r.requests[intent.ID]
		if got := mustValue(run.EncodePayload(request)); !got.Equal(sent) {
			t.Errorf("%s\nmodel received %s\nlog rebuilds   %s", intent.ID, sent.JSON(), got.JSON())
		}
	}
	if calls != len(r.requests) {
		t.Fatalf("the log holds %d model requests, the model received %d", calls, len(r.requests))
	}
}

func awaitUnknownModel(t *testing.T, runtime *run.Runtime, root run.ProcessID) run.EffectRequest {
	t.Helper()
	var lost run.EffectRequest
	awaitInspection(t, runtime, root, func(view run.TreeInspection) bool {
		process, _ := view.Process(root)
		if len(process.PendingEffects) != 1 || process.PendingEffects[0].Outcome.Status() != run.SettlementStatusUnknown {
			return false
		}
		lost = process.PendingEffects[0].Request
		return true
	})
	return lost
}

func TestTheLogRebuildsEveryRequestTheModelReceived(t *testing.T) {
	const rounds = 5
	latestExchange := func(messages []chat.Message) []chat.Message {
		for index, message := range slices.Backward(messages) {
			if message.Role == chat.RoleAssistant {
				return slices.Concat(messages[:1], messages[index:])
			}
		}
		return messages
	}
	tools := mustValue(NewToolSet(ToolSetConfig{Entries: []ToolEntry{
		{Tool: scriptTool{name: "lookup", discover: discoveryFromSearch, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
			return tool.Result{Output: mustValue(tool.NewJSONOutput([]byte(`{"loaded":["hidden"]}`)))}, nil
		}}},
		{Tool: scriptTool{name: "hidden", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
			return tool.Result{Output: tool.NewTextOutput("found")}, nil
		}}, Loading: chat.ToolLoadingDeferred},
	}}))
	note := func(text string) chat.Message { return chat.NewUserMessage(chat.NewTextPart(text)) }
	for name, configure := range map[string]func(*Config){
		"appended": func(*Config) {},
		"policy keeps the latest exchange": func(c *Config) {
			c.ContextPolicy = func(request *chat.Request) ([]chat.Message, error) { return latestExchange(request.Messages), nil }
		},
		"policy adds to every request": func(c *Config) {
			c.ContextPolicy = func(request *chat.Request) ([]chat.Message, error) {
				return append(request.Messages, note(fmt.Sprint("policy ", len(request.Messages)))), nil
			}
		},
		"prepared": func(c *Config) {
			c.ContextPreparer = contextPreparerFunc(func(_ context.Context, invocation ContextInvocation) (PreparedContext, error) {
				messages := invocation.Request().Messages
				once := &Input{Messages: append(slices.Clone(messages), note("once")), Options: chat.Options{Temperature: new(0.5)}}
				switch invocation.Sequence() {
				case 1:
					return PreparedContext{}, nil
				case 2:
					return PreparedContext{Request: once}, nil
				case 3:
					return PreparedContext{Messages: latestExchange(messages)}, nil
				case 4:
					return PreparedContext{Messages: latestExchange(messages), Request: &Input{Messages: []chat.Message{note("summary")}}}, nil
				default:
					return PreparedContext{Messages: append(messages, note("retrieved"))}, nil
				}
			})
		},
	} {
		for restored, interval := range map[string]uint64{"log": 0, "checkpoint": 1} {
			t.Run(name+"/recovered from "+restored, func(t *testing.T) {
				var received receivedRequests
				config := Config{
					Tools: tools,
					Model: CallModel(chat.ModelFunc(func(ctx context.Context, request *chat.Request) (*chat.Response, error) {
						switch sequence := received.record(ctx, request); sequence {
						case 3:
							return nil, errors.New("connection lost")
						case rounds:
							return finalResponse("done"), nil
						default:
							return callResponse(requested("lookup", fmt.Sprint("call-", sequence))), nil
						}
					})),
				}
				if configure(&config); config.ContextPolicy != nil || config.ContextPreparer != nil {
					config.Revision = "recorded"
				}
				store := run.NewMemoryStore()
				first := conformancetest.Runtime(t, run.Config{Store: store, CheckpointInterval: interval})
				handle := startInteraction(t, first, compileTest(t, first, config))
				awaitUnknownModel(t, first, handle.ID())
				if err := first.Close(t.Context()); err != nil {
					t.Fatal(err)
				}

				second := conformancetest.Runtime(t, run.Config{Store: store, CheckpointInterval: interval})
				program := compileTest(t, second, config)
				recovered := mustValue(second.Recover(t.Context(), program, handle.ID()))
				lost := awaitUnknownModel(t, second, handle.ID())
				if _, err := recovered.DeliverSignals(t.Context(), steer(t, "steered")); err != nil {
					t.Fatal(err)
				}
				outcome := mustValue(SettleModelResult(program, lost, callResponse(requested("hidden", "recovered"))))
				if err := recovered.ResolveUnknownEffect(t.Context(), lost.ID(), outcome); err != nil {
					t.Fatal(err)
				}
				awaitOutput(t, recovered)

				log := mustValue(second.History(t.Context(), handle.ID()))
				received.check(t, program.ProgramRef(), log)
				if err := second.Restorable(t.Context(), program, log); err != nil {
					t.Fatal(err)
				}
				if settled := mustValue(ProjectHistory(log, program.ProgramRef())).SettledResults(); len(settled) != rounds-1 {
					t.Fatalf("projected %d tool rounds", len(settled))
				}
			})
		}
	}
}

func TestTheLogHoldsEachMessageOnce(t *testing.T) {
	const rounds = 6
	_, program, log := toolRoundHistory(t, rounds)
	body := string(mustValue(run.EncodePayload(log)).JSON())
	for round := range rounds {
		// The response proposes the call, its own Effect names it, and the
		// result echoes it. No later dispatch repeats any of them.
		if got := strings.Count(body, fmt.Sprintf(`"call-%d"`, round+1)); got != 3 {
			t.Errorf("round %d appears %d times in the log", round+1, got)
		}
	}
	for _, once := range []string{`"offering"`, testInput().Messages[0].Text()} {
		if got := strings.Count(body, once); got != 1 {
			t.Errorf("%s was recorded %d times", once, got)
		}
	}
	history := mustValue(ProjectHistory(log, program.ProgramRef()))
	if len(history.requests) != rounds+1 {
		t.Fatalf("rebuilt %d requests", len(history.requests))
	}
	partial := log
	partial.Entries = partial.Entries[1:]
	if _, err := ProjectHistory(partial, program.ProgramRef()); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("projected a history without its start: %v", err)
	}
	if undeclared := mustValue(ProjectHistory(log)); len(undeclared.requests) != 0 || len(undeclared.SettledResults()) != 0 {
		t.Fatal("read a program the caller did not declare")
	}
}

func TestAContextChangeMustFitTheConversationItFollows(t *testing.T) {
	base := testInput().Messages
	for _, change := range []messageChange{{}, {Keep: 2}, {Keep: 2, Messages: base}} {
		if messages, err := change.apply(base); !errors.Is(err, ErrInvalidProtocol) {
			t.Errorf("%+v produced %v, %v", change, messages, err)
		}
	}
	process := recordedProcess{messages: base}
	if err := process.advance(1, contextChange{messageChange: messageChange{Keep: 1}}, nil); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("a first dispatch without an offering: %v", err)
	}
}

// The log holds a conversation once however many model calls repeat it, so
// both the bytes per round and the cost of reading it back stay flat.
func BenchmarkRecordedConversation(b *testing.B) {
	for _, rounds := range []int{16, 64} {
		b.Run(fmt.Sprint(rounds), func(b *testing.B) {
			_, program, log := toolRoundHistory(b, rounds)
			size := 0
			for _, entry := range log.Entries {
				size += mustValue(run.EncodePayload(entry)).Size()
			}
			b.ReportAllocs()
			for b.Loop() {
				if _, err := ProjectHistory(log, program.ProgramRef()); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportMetric(float64(size)/float64(rounds), "log-B/round")
			b.ReportMetric(float64(b.Elapsed().Nanoseconds())/float64(b.N)/float64(rounds), "ns/round")
		})
	}
}
