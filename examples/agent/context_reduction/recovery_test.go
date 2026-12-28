package main

import (
	"context"
	"crypto/rand"
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

const (
	lostToolRound       uint64 = 5
	recoveryTestTimeout        = 2 * time.Minute
)

type confirmedToolCall struct {
	Key    tool.IdempotencyKey
	Output tool.Output
}

func requestKey(request run.EffectRequest) tool.IdempotencyKey {
	invocation, err := interaction.ToolInvocationFromRequest(request)
	if err != nil {
		return ""
	}
	return invocation.IdempotencyKey()
}

type losingReportTool struct {
	tool.Tool
	confirmed chan confirmedToolCall
}

func (l losingReportTool) Call(ctx context.Context, input tool.Invocation) (tool.Result, error) {
	output, err := l.Tool.Call(ctx, input)
	if err != nil {
		return tool.Result{}, err
	}
	var arguments readReport
	if err := jsonv2.Unmarshal([]byte(input.Arguments()), &arguments, jsonv2.RejectUnknownMembers(true)); err != nil {
		return tool.Result{}, err
	}
	if uint64(arguments.Index+1) == lostToolRound {
		select {
		case l.confirmed <- confirmedToolCall{Key: input.IdempotencyKey(), Output: output.Output.Clone()}:
			return tool.Result{}, errors.New("confirmed report response was lost")
		case <-ctx.Done():
			return tool.Result{}, ctx.Err()
		}
	}
	return output, nil
}

type contextProbe struct {
	mu       sync.Mutex
	requests []*chat.Request
	last     *chat.Request
}

func (c *contextProbe) PrepareContext(ctx context.Context, invocation interaction.ContextInvocation) (interaction.PreparedContext, error) {
	request := invocation.Request()
	prepared, err := (duplicateToolOutputReducer{}).PrepareContext(ctx, invocation)
	if err != nil {
		return interaction.PreparedContext{}, err
	}
	if !reflect.DeepEqual(request, invocation.Request()) {
		return interaction.PreparedContext{}, errors.New("reducer mutated the original request")
	}
	effective, err := invocation.RequestFor(prepared)
	if err != nil {
		return interaction.PreparedContext{}, err
	}
	c.mu.Lock()
	c.requests = append(c.requests, request)
	c.last = effective
	c.mu.Unlock()
	return prepared, nil
}

func (c *contextProbe) LastEffective() *chat.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last.Clone()
}

func (c *contextProbe) Requests() []*chat.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	requests := make([]*chat.Request, len(c.requests))
	for index, request := range c.requests {
		requests[index] = request.Clone()
	}
	return requests
}

func TestRestoredContextDoesNotRegrowOrChangeAuthority(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), recoveryTestTimeout)
	defer cancel()
	task := contextTasks()[2]
	reader, err := reportTool(task)
	if err != nil {
		t.Fatal(err)
	}
	store := run.NewMemoryStore()

	confirmed := make(chan confirmedToolCall, 1)
	originalProbe := &contextProbe{}
	runtime, program := openContextRun(ctx, t, store, task, originalProbe, losingReportTool{Tool: reader, confirmed: confirmed})
	root, err := runtime.Start(ctx, program, run.StartRequest[interaction.Input]{ID: run.StartID{Scope: "test", Key: rand.Text()}, Input: contextInput()})
	if err != nil {
		t.Fatal(err)
	}
	receipt := awaitLostToolCall(ctx, t, runtime, root.ID(), confirmed)
	if pauseErr := root.Pause(ctx, "restore committed context while the tool is unknown"); pauseErr != nil {
		t.Fatal(pauseErr)
	}
	effectiveBefore := originalProbe.LastEffective()
	checkRetainedToolCall(ctx, t, store, root.ID(), receipt)
	if closeErr := runtime.Close(ctx); closeErr != nil {
		t.Fatal(closeErr)
	}

	probe := &contextProbe{}
	replacement, recoveredProgram := openContextRun(ctx, t, store, task, probe, reader)
	if recoveredProgram.Ref() != program.Ref() {
		t.Fatal("instrumentation changed the program binding")
	}
	restored, err := replacement.Recover(ctx, recoveredProgram, root.ID())
	if err != nil {
		t.Fatal(err)
	}
	resolveLostToolCall(ctx, t, replacement, restored, recoveredProgram, receipt)
	if _, awaitErr := restored.Await(ctx); awaitErr != nil {
		t.Fatal(awaitErr)
	}

	recorded, err := captureContext(ctx, replacement, restored.ID(), recoveredProgram.Ref())
	if err != nil {
		t.Fatal(err)
	}
	if text, answerErr := answer(recorded); answerErr != nil || text != task.Expected {
		t.Fatalf("recovery degraded quality: %q %v", text, answerErr)
	}
	requests := probe.Requests()
	if len(originalProbe.Requests()) != int(lostToolRound) || len(requests) != reportRounds+1-int(lostToolRound) || len(recorded.ModelCalls()) != reportRounds+1 || len(recorded.ToolCalls()) != reportRounds {
		t.Fatalf("recovery replayed work or lost history: before=%d after=%d model=%d tool=%d", len(originalProbe.Requests()), len(requests), len(recorded.ModelCalls()), len(recorded.ToolCalls()))
	}
	if !recorded.HistoryComplete() {
		t.Fatal("recovery fragmented retained history")
	}
	for _, effective := range requests {
		if len(effective.Messages) < len(effectiveBefore.Messages) || !reflect.DeepEqual(effective.Messages[:len(effectiveBefore.Messages)], effectiveBefore.Messages) {
			t.Fatal("pre-reduction recovered context regrew or lost committed evidence")
		}
		if !reflect.DeepEqual(effective.Tools, effectiveBefore.Tools) || !reflect.DeepEqual(effective.ToolChoice, effectiveBefore.ToolChoice) || !reflect.DeepEqual(effective.Options, effectiveBefore.Options) {
			t.Fatal("recovery changed tool authority or model options")
		}
	}
}

func openContextRun(ctx context.Context, t *testing.T, store run.Store, task contextTask, probe *contextProbe, reader tool.Tool) (*run.Runtime, run.Program[interaction.Input, interaction.Output]) {
	t.Helper()
	runtime, err := run.New(ctx, run.Config{Store: store, Build: contextBuild})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := closeRuntime(ctx, runtime); closeErr != nil {
			t.Error(closeErr)
		}
	})
	program, err := compileContext(runtime.Build(), contextProgramConfig{
		Task:   task,
		Model:  contextModel{rounds: len(task.Documents)},
		Policy: contextPolicy{ID: duplicateOutputPolicyID, Reducer: probe},
		Reader: reader,
	})
	if err != nil {
		t.Fatal(err)
	}
	return runtime, program
}

// awaitLostToolCall returns the call that the tool confirmed, once the runtime
// has recorded that it does not know the outcome.
func awaitLostToolCall(ctx context.Context, t *testing.T, runtime *run.Runtime, root run.ProcessID, confirmed <-chan confirmedToolCall) confirmedToolCall {
	t.Helper()
	var receipt confirmedToolCall
	select {
	case receipt = <-confirmed:
	case <-ctx.Done():
		t.Fatal("confirmed tool result missing", ctx.Err())
	}
	awaitRecoveryState(ctx, t, runtime, root, "the confirmed tool outcome to become unknown", func(view run.TreeInspection) bool {
		process, ok := view.Process(root)
		if !ok {
			return false
		}
		return slices.ContainsFunc(process.PendingEffects, func(pending run.PendingEffect) bool {
			return requestKey(pending.Request) == receipt.Key && pending.Outcome.Status() == run.SettlementStatusUnknown
		})
	})
	return receipt
}

// checkRetainedToolCall checks that the log still holds the request of the
// lost call after it has been stored as JSON.
func checkRetainedToolCall(ctx context.Context, t *testing.T, store run.Store, root run.ProcessID, receipt confirmedToolCall) {
	t.Helper()
	head, found, err := store.Load(ctx, root)
	if err != nil || !found {
		t.Fatalf("acknowledged log found=%t error=%v", found, err)
	}
	encoded, err := jsonv2.Marshal(head)
	if err != nil {
		t.Fatal(err)
	}
	var retained run.Log
	if decodeErr := jsonv2.Unmarshal(encoded, &retained, jsonv2.RejectUnknownMembers(true)); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	view, err := retained.Inspect()
	if err != nil {
		t.Fatal(err)
	}
	process, _ := view.Process(root)
	if len(process.PendingEffects) != 1 || requestKey(process.PendingEffects[0].Request) != receipt.Key {
		t.Fatal("confirmed outcome lost its frozen request")
	}
}

// resolveLostToolCall gives the recovered tree the outcome that the tool
// confirmed, and lets it go on.
func resolveLostToolCall(ctx context.Context, t *testing.T, runtime *run.Runtime, restored *run.Handle[interaction.Output], program run.Program[interaction.Input, interaction.Output], receipt confirmedToolCall) {
	t.Helper()
	view, err := runtime.Inspect(ctx, restored.ID())
	if err != nil {
		t.Fatal(err)
	}
	process, _ := view.Process(restored.ID())
	if len(process.PendingEffects) != 1 {
		t.Fatal("unknown effect disappeared at recovery")
	}
	request := process.PendingEffects[0].Request
	settlement, err := interaction.SettleToolResult(program, request, tool.Result{Output: receipt.Output}, interaction.ResultSucceeded)
	if err != nil {
		t.Fatal(err)
	}
	if err = restored.ResolveUnknownEffect(ctx, request.ID(), settlement); err != nil {
		t.Fatal(err)
	}
	if err = restored.Resume(ctx); err != nil {
		t.Fatal(err)
	}
}

func awaitRecoveryState(ctx context.Context, t *testing.T, runtime *run.Runtime, root run.ProcessID, phase string, ready func(run.TreeInspection) bool) {
	t.Helper()
	for view, err := range runtime.Watch(ctx, root) {
		if err != nil {
			t.Fatalf("waiting for %s: %v", phase, err)
		}
		if ready(view) {
			return
		}
		if process, ok := view.Process(root); ok && process.Termination.Valid() {
			t.Fatalf("waiting for %s: root ended with %v", phase, process.Termination)
		}
	}
}
