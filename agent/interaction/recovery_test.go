package interaction

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/tool"
)

var errToolSettlementCrash = errors.New("tool settlement writer stopped")

type toolSettlementBarrier struct {
	store     run.Store
	committed bool
	blocked   bool
	tool      run.EffectID
	reached   chan run.EffectID
	release   chan struct{}
	once      sync.Once
}

func (t *toolSettlementBarrier) Append(ctx context.Context, batch run.Batch) error {
	entries := batch.Entries()
	for _, entry := range entries {
		step, ok := entry.Record.(run.Stepped)
		if !ok {
			continue
		}
		for intent := range step.Intents() {
			declared, err := DecodeDispatchIntent(intent.Effect)
			_, isTool := declared.(ToolCallIntent)
			if err != nil {
				return err
			}
			if isTool {
				t.tool = intent.ID
			}
		}
	}
	selected := false
	for _, entry := range entries {
		if settled, ok := entry.Record.(run.EffectSettled); ok && settled.ID == t.tool && !t.blocked {
			selected = true
			t.blocked = true
			break
		}
	}
	if !selected {
		return t.store.Append(ctx, batch)
	}
	if t.committed {
		if err := t.store.Append(ctx, batch); err != nil {
			return err
		}
	}
	t.reached <- t.tool
	select {
	case <-t.release:
		return errToolSettlementCrash
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (t *toolSettlementBarrier) Load(ctx context.Context, root run.ProcessID) (run.Log, bool, error) {
	return t.store.Load(ctx, root)
}

func (t *toolSettlementBarrier) Read(ctx context.Context, root run.ProcessID, after run.LSN) iter.Seq2[run.Entry, error] {
	return t.store.Read(ctx, root, after)
}

func (t *toolSettlementBarrier) stop() { t.once.Do(func() { close(t.release) }) }

func TestToolSettlementCrashRespectsCommittedOutcomeAndIdempotency(t *testing.T) {
	for _, idempotent := range []bool{false, true} {
		for _, committed := range []bool{false, true} {
			declaration, phase := "unreplayable", "before-append"
			if idempotent {
				declaration = "idempotent"
			}
			if committed {
				phase = "after-append"
			}
			t.Run(declaration+"/"+phase, func(t *testing.T) {
				store := run.NewMemoryStore()
				barrier := &toolSettlementBarrier{store: store, committed: committed, reached: make(chan run.EffectID, 1), release: make(chan struct{})}
				defer barrier.stop()
				original := conformancetest.Runtime(t, run.Config{Store: barrier})
				var toolCalls, modelCalls atomic.Int32
				var keysMu sync.Mutex
				var keys []tool.IdempotencyKey
				executable := scriptTool{name: "write", direct: true, idempotent: idempotent, invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
					toolCalls.Add(1)
					keysMu.Lock()
					keys = append(keys, input.IdempotencyKey())
					keysMu.Unlock()
					return tool.Result{Output: tool.NewTextOutput("verified")}, nil
				}}
				tools := must(NewToolSet(ToolSetConfig{Entries: []ToolEntry{{Tool: executable}}}))
				program := compileTest(t, original, Config{Tools: tools, Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
					modelCalls.Add(1)
					return callResponse(requested("write", "call")), nil
				}))})
				handle := startInteraction(t, original, program)
				ctx, cancel := context.WithTimeout(t.Context(), interactionTestTimeout)
				defer cancel()
				var intended run.EffectID
				select {
				case intended = <-barrier.reached:
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
				recoveredRuntime := conformancetest.Runtime(t, run.Config{Store: store})
				recovered := must(recoveredRuntime.Recover(ctx, program, handle.ID()))
				if !committed && !idempotent {
					log := awaitLog(t, recoveredRuntime, handle.ID(), func(log run.Log) bool {
						for _, entry := range log.Entries {
							if settled, ok := entry.Record.(run.EffectSettled); ok && settled.ID == intended && settled.Outcome.Status() == run.SettlementStatusUnknown {
								return true
							}
						}
						return false
					})
					view := must(log.Inspect())
					process, _ := view.Process(handle.ID())
					if len(process.PendingEffects) != 1 {
						t.Fatal("unknown tool obligation lost")
					}
					request := process.PendingEffects[0].Request
					settlement := must(SettleToolResult(program, request, tool.Result{Output: tool.NewTextOutput("verified")}, ResultSucceeded))
					if err := recovered.ResolveUnknownEffect(ctx, intended, settlement); err != nil {
						t.Fatal(err)
					}
				}
				output := awaitOutput(t, recovered)
				if len(output.DirectToolResults) != 1 {
					t.Fatal("tool output not recovered")
				}
				expected := int32(1)
				if !committed && idempotent {
					expected = 2
				}
				if toolCalls.Load() != expected || modelCalls.Load() != 1 {
					t.Fatalf("tools=%d models=%d", toolCalls.Load(), modelCalls.Load())
				}
				keysMu.Lock()
				for _, key := range keys {
					if key != idempotencyKey(intended) {
						t.Error("replay changed the logical call's idempotency key")
					}
				}
				keysMu.Unlock()
				barrier.stop()
				if _, err := handle.Await(ctx); !errors.Is(err, errToolSettlementCrash) {
					t.Fatalf("old writer result=%v", err)
				}
			})
		}
	}
}

func TestToolInputWaitRecoversWithoutRepeatingItsEffect(t *testing.T) {
	store := run.NewMemoryStore()
	original := conformancetest.Runtime(t, run.Config{Store: store, CheckpointInterval: 1})
	var calls atomic.Int32
	executable := scriptTool{name: "approve", direct: true, invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
		calls.Add(1)
		if continuation, resumed := input.Continuation(); resumed {
			if string(continuation.Response()) != `"yes"` {
				return tool.Result{}, errors.New("changed answer")
			}
			return tool.Result{Output: tool.NewTextOutput("approved")}, nil
		}
		question := must(newInputRequest([]byte(`"approve?"`), []byte(`{"type":"string"}`), []byte(`{}`)))
		return tool.Result{InputRequest: &question}, nil
	}}
	program := compileTest(t, original, Config{Tools: toolSetTest(t, executable), Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return callResponse(requested("approve", "call")), nil
	}))})
	handle := startInteraction(t, original, program)
	var wait PendingToolInput
	awaitInspection(t, original, handle.ID(), func(view run.TreeInspection) bool {
		inputs := PendingToolInputs(program, view)
		if len(inputs) == 1 {
			wait = inputs[0]
			return true
		}
		return false
	})
	if err := original.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	restoredRuntime := conformancetest.Runtime(t, run.Config{Store: store})
	restored := must(restoredRuntime.Recover(t.Context(), program, handle.ID()))
	view := must(restoredRuntime.Inspect(t.Context(), restored.ID()))
	process, _ := view.Process(handle.ID())
	if len(process.Waits) != 1 || process.Waits[0].Key.ID(handle.ID()) != wait.WaitID() || calls.Load() != 1 {
		t.Fatal("recovery repeated the question effect or changed its identity")
	}
	if err := restored.Answer(t.Context(), wait.WaitID(), "yes"); err != nil {
		t.Fatal(err)
	}
	awaitOutput(t, restored)
	if calls.Load() != 2 {
		t.Fatalf("calls=%d", calls.Load())
	}
}

func TestLostToolQuestionCanBeResolvedWithoutRepeatingTheCall(t *testing.T) {
	store := run.NewMemoryStore()
	barrier := &toolSettlementBarrier{store: store, reached: make(chan run.EffectID, 1), release: make(chan struct{})}
	defer barrier.stop()
	original := conformancetest.Runtime(t, run.Config{Store: barrier})
	firstQuestion := must(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`{"phase":1}`)))
	secondQuestion := must(newInputRequest([]byte(`"Give a reason."`), []byte(`{"type":"string"}`), []byte(`{"phase":2}`)))
	keys := make(chan tool.IdempotencyKey, 3)
	var initialCalls, modelCalls atomic.Int32
	executable := scriptTool{name: "approve", direct: true, invoke: func(_ context.Context, input tool.Invocation) (tool.Result, error) {
		keys <- input.IdempotencyKey()
		continuation, resumed := input.Continuation()
		if !resumed {
			initialCalls.Add(1)
			return tool.Result{InputRequest: &firstQuestion}, nil
		}
		switch string(continuation.State()) {
		case `{"phase":1}`:
			if string(continuation.Response()) != `true` {
				return tool.Result{}, errors.New("first answer changed")
			}
			return tool.Result{InputRequest: &secondQuestion}, nil
		case `{"phase":2}`:
			if string(continuation.Response()) != `"reviewed"` {
				return tool.Result{}, errors.New("second answer changed")
			}
			return tool.Result{Output: tool.NewTextOutput("approved after review")}, nil
		default:
			return tool.Result{}, errors.New("continuation state changed")
		}
	}}
	program := compileTest(t, original, Config{Tools: toolSetTest(t, executable), Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		modelCalls.Add(1)
		return callResponse(requested("approve", "call")), nil
	}))})
	handle := startInteraction(t, original, program)
	ctx, cancel := context.WithTimeout(t.Context(), interactionTestTimeout)
	defer cancel()
	var intended run.EffectID
	select {
	case intended = <-barrier.reached:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	replacement := conformancetest.Runtime(t, run.Config{Store: store})
	recovered := must(replacement.Recover(ctx, program, handle.ID()))
	log := awaitLog(t, replacement, handle.ID(), func(log run.Log) bool {
		view := must(log.Inspect())
		process, _ := view.Process(handle.ID())
		return len(process.PendingEffects) == 1 && process.PendingEffects[0].Outcome.Status() == run.SettlementStatusUnknown
	})
	if inputs := PendingToolInputs(program, must(log.Inspect())); len(inputs) != 0 {
		t.Fatal("uncommitted question became answerable")
	}
	view := must(log.Inspect())
	process, _ := view.Process(handle.ID())
	request := process.PendingEffects[0].Request
	resolved := must(SettleToolResult(program, request, tool.Result{InputRequest: &firstQuestion}, ResultSucceeded))
	if err := recovered.ResolveUnknownEffect(ctx, intended, resolved); err != nil {
		t.Fatal(err)
	}
	var firstWait, secondWait PendingToolInput
	awaitInspection(t, replacement, handle.ID(), func(view run.TreeInspection) bool {
		inputs := PendingToolInputs(program, view)
		if len(inputs) == 1 {
			firstWait = inputs[0]
			return true
		}
		return false
	})
	if firstWait.WaitID().Process != recovered.ID() || string(firstWait.Prompt().JSON()) != `"Approve?"` {
		t.Fatal("recovered question changed its process or prompt")
	}
	if err := recovered.Answer(ctx, firstWait.WaitID(), true); err != nil {
		t.Fatal(err)
	}
	awaitInspection(t, replacement, handle.ID(), func(view run.TreeInspection) bool {
		inputs := PendingToolInputs(program, view)
		if len(inputs) == 1 && inputs[0].WaitID() != firstWait.WaitID() {
			secondWait = inputs[0]
			return true
		}
		return false
	})
	if secondWait.WaitID().Process != recovered.ID() || string(secondWait.Prompt().JSON()) != `"Give a reason."` {
		t.Fatal("continuation question lost its own identity")
	}
	if err := recovered.Answer(ctx, firstWait.WaitID(), true); err != nil {
		t.Fatal("retry of an acknowledged answer changed outcome", err)
	}
	if err := recovered.Answer(ctx, secondWait.WaitID(), "reviewed"); err != nil {
		t.Fatal(err)
	}
	output := awaitOutput(t, recovered)
	if initialCalls.Load() != 1 || modelCalls.Load() != 1 || len(output.DirectToolResults) != 1 {
		t.Fatal("question recovery repeated external work or lost the final result")
	}
	if text, textual := output.DirectToolResults[0].Output.Text(); !textual || text != "approved after review" {
		t.Fatal("recovered continuation changed its final output")
	}
	for range 3 {
		if key := <-keys; key != idempotencyKey(intended) {
			t.Fatalf("continuation key %s changed the logical call %s", key, intended)
		}
	}
	completed := must(replacement.History(t.Context(), handle.ID()))
	if inputs := PendingToolInputs(program, must(completed.Inspect())); len(inputs) != 0 {
		t.Fatal("completed call retained an answerable question")
	}
	rounds := must(ProjectHistory(completed, program.Ref())).SettledResults()
	if len(rounds) != 1 || !rounds[0].Complete() || rounds[0].Entries()[0].Reference != intended {
		t.Fatal("continuations created additional logical calls")
	}
	barrier.stop()
	if _, err := handle.Await(ctx); !errors.Is(err, errToolSettlementCrash) {
		t.Fatal("old writer did not report its lost settlement", err)
	}
}

func TestSteeringWhileModelIsPendingSurvivesRecovery(t *testing.T) {
	store := run.NewMemoryStore()
	original := conformancetest.Runtime(t, run.Config{Store: store, CheckpointInterval: 1})
	dispatched := make(chan struct{})
	var models atomic.Int32
	model := chat.ModelFunc(func(ctx context.Context, request *chat.Request) (*chat.Response, error) {
		if models.Add(1) == 1 {
			close(dispatched)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		if request.Messages[len(request.Messages)-1].Text() != "new guidance" {
			return nil, errors.New("steering was not applied")
		}
		return finalResponse("steered"), nil
	})
	program := compileTest(t, original, Config{Model: CallModel(model)})
	handle := startInteraction(t, original, program)
	select {
	case <-dispatched:
	case <-time.After(interactionTestTimeout):
		t.Fatal("model did not start")
	}
	signal := must(NewSteerSignal(must(run.ParseSignalID("guidance")), chat.NewUserMessage(chat.NewTextPart("new guidance"))))
	if _, err := handle.DeliverSignals(t.Context(), signal); err != nil {
		t.Fatal(err)
	}
	awaitLog(t, original, handle.ID(), func(log run.Log) bool {
		for _, entry := range log.Entries {
			if step, ok := entry.Record.(run.Stepped); ok && step.Process == handle.ID() && step.Signals == 1 {
				return true
			}
		}
		return false
	})
	if err := original.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	restoredRuntime := conformancetest.Runtime(t, run.Config{Store: store})
	restored := must(restoredRuntime.Recover(t.Context(), program, handle.ID()))
	log := awaitLog(t, restoredRuntime, handle.ID(), func(log run.Log) bool {
		view, err := log.Inspect()
		if err != nil {
			t.Fatal(err)
		}
		process, _ := view.Process(handle.ID())
		return len(process.PendingEffects) == 1 && process.PendingEffects[0].Outcome.Status() == run.SettlementStatusUnknown
	})
	view := must(log.Inspect())
	process, _ := view.Process(handle.ID())
	pending := process.PendingEffects[0]
	settlement := must(SettleModelResult(program, pending.Request, finalResponse("previous answer")))
	if err := restored.ResolveUnknownEffect(t.Context(), pending.Request.ID(), settlement); err != nil {
		t.Fatal(err)
	}
	output := awaitOutput(t, restored)
	if output.ModelResponse.Text() != "steered" || models.Load() != 2 {
		t.Fatal("pending steering did not own the next model request")
	}
}

func TestStoppedWriterDoesNotFailAnInteraction(t *testing.T) {
	answer := CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) { return finalResponse("answered"), nil }))
	for _, kind := range []invocation.FailureKind{invocation.FailureNotExecuted, invocation.FailureFailed} {
		stopped := func(ctx context.Context) error {
			<-ctx.Done()
			return &invocation.Failure{Kind: kind, Cause: fmt.Errorf("send the request: %w", ctx.Err())}
		}
		for name, config := range map[string]Config{
			"model call": {Model: CallModel(chat.ModelFunc(func(ctx context.Context, _ *chat.Request) (*chat.Response, error) {
				return nil, stopped(ctx)
			}))},
			"context preparation": {Model: answer, ContextPreparer: ContextPreparerFunc(func(ctx context.Context, _ ContextInvocation) (PreparedContext, error) {
				return PreparedContext{}, stopped(ctx)
			})},
		} {
			t.Run(name+"/"+string(kind), func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					store := run.NewMemoryStore()
					original := conformancetest.Runtime(t, run.Config{Store: store})
					program := compileTest(t, original, config)
					handle := startInteraction(t, original, program)
					synctest.Wait()
					if err := original.Close(t.Context()); err != nil {
						t.Fatal(err)
					}
					replacement := conformancetest.Runtime(t, run.Config{Store: store})
					recovered := must(replacement.Recover(t.Context(), program, handle.ID()))
					synctest.Wait()
					process, _ := must(replacement.Inspect(t.Context(), recovered.ID())).Process(recovered.ID())
					if process.Status != run.StatusWaiting || len(process.PendingEffects) != 1 || process.PendingEffects[0].Outcome.Status() != run.SettlementStatusUnknown {
						t.Fatalf("the stop of the writer became an outcome: %s %+v %+v", process.Status, process.Termination, process.PendingEffects)
					}
				})
			})
		}
	}
}
