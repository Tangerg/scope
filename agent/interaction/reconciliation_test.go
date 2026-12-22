package interaction

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestPortableToolRecoveryEnforcesTheCompleteResultContract(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	var calls atomic.Int32
	executable := scriptTool{name: "write", direct: true, discover: func(output tool.Output) (*chat.ToolDiscoveryResult, error) {
		if output.Details == nil {
			return nil, nil
		}
		return discoveryFromSearch(output)
	}, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		calls.Add(1)
		return tool.Result{}, errors.New("receipt was lost")
	}}
	tools := mustValue(NewToolSet(ToolSetConfig{Entries: []ToolEntry{
		{Tool: executable}, {Tool: scriptTool{name: "hidden"}, Loading: chat.ToolLoadingDeferred},
		{Tool: scriptTool{name: "report.read"}, Loading: chat.ToolLoadingDeferred},
	}}))
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return callResponse(requested("write", "call")), nil
	})
	program := compileTest(t, runtime, Config{Tools: tools, Model: CallModel(model)})
	handle := startInteraction(t, runtime, program)
	var request run.EffectRequest
	awaitInspection(t, runtime, handle.ID(), func(view run.TreeInspection) bool {
		process, _ := view.Process(handle.ID())
		if len(process.PendingEffects) == 1 && process.PendingEffects[0].Outcome.Status() == run.SettlementStatusUnknown {
			request = process.PendingEffects[0].Request
			return true
		}
		return false
	})
	question := mustValue(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`{"private":"state"}`)))
	for _, row := range []struct {
		name        string
		result      tool.Result
		disposition ResultDisposition
	}{
		{"invalid disposition", tool.Result{}, ResultInvalid},
		{"malformed details", tool.Result{Output: tool.Output{Details: []byte(`{`)}}, ResultSucceeded},
		{"invalid question", tool.Result{InputRequest: new(tool.InputRequest)}, ResultSucceeded},
		{"question and output", tool.Result{InputRequest: &question, Output: tool.NewTextOutput("already completed")}, ResultSucceeded},
		{"failed question", tool.Result{InputRequest: &question}, ResultFailed},
		{"rejected question", tool.Result{InputRequest: &question}, ResultRejected},
	} {
		t.Run(row.name, func(t *testing.T) {
			settlement, err := SettleToolResult(program, request, row.result, row.disposition)
			if !errors.Is(err, ErrInvalidProtocol) || settlement.Valid() {
				t.Fatal("invalid investigated result acquired settlement authority", settlement, err)
			}
		})
	}
	if settlement, err := SettleToolResult(run.Program[Input, Output]{}, request, tool.Result{}, ResultSucceeded); !errors.Is(err, run.ErrInvalidProgram) || settlement.Valid() {
		t.Fatal("an unbound Program settled the effect", err)
	}
	foreign := compileTest(t, runtime, Config{Tools: tools, Model: CallModel(model), MaxModelCalls: run.NewQuota(1)})
	if settlement, err := SettleToolResult(foreign, request, tool.Result{}, ResultSucceeded); !errors.Is(err, ErrInvalidProtocol) || settlement.Valid() {
		t.Fatal("foreign binding settled the effect", err)
	}
	if settlement, err := SettleToolResult(program, run.EffectRequest{}, tool.Result{}, ResultSucceeded); !errors.Is(err, ErrInvalidProtocol) || settlement.Valid() {
		t.Fatal("recovery fabricated a missing request", err)
	}
	if _, err := SettleModelResult(program, request, finalResponse("wrong variant")); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("tool effect accepted a model result", err)
	}
	if _, err := SettlePreparedContext(program, request, PreparedContext{Messages: testInput().Messages}); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("tool effect accepted a prepared context", err)
	}
	for _, disposition := range []ResultDisposition{ResultSucceeded, ResultFailed, ResultRejected} {
		settlement := mustValue(SettleToolResult(program, request, tool.Result{}, disposition))
		observed := mustValue(DecodeToolSettlement(requested("write", "call"), settlement))
		if settlement.Status() != run.SettlementStatusSucceeded || observed.Result == nil || observed.Result.IsError != (disposition != ResultSucceeded) || len(observed.Result.Output.Content) != 0 {
			t.Fatal("empty, definite output changed its semantic disposition")
		}
	}
	result := tool.Result{Output: tool.NewTextOutput("verified once")}
	result.Output.Details = []byte(`{"loaded":["hidden"]}`)
	settlement := mustValue(SettleToolResult(program, request, result, ResultSucceeded))
	result.Output.Content[0].Text = "changed after validation"
	result.Output.Details[0] = '['
	retained := mustValue(operationToolCall.decodeResult(settlement.Payload())).ToolResult.Completion
	if retained.Discovery == nil || !slices.Equal(retained.Discovery.Loaded, []string{"hidden"}) || retained.Output.Content[0].Text != "verified once" {
		t.Fatal("investigated evidence was not frozen at admission")
	}
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), settlement); err != nil {
		t.Fatal(err)
	}
	output := awaitOutput(t, handle)
	if calls.Load() != 1 || len(output.DirectToolResults) != 1 || output.DirectToolResults[0].Output.Content[0].Text != "verified once" {
		t.Fatal("recovery repeated the external write or lost admitted evidence")
	}
}

type toolSearchFunc func(context.Context, string, ToolDirectory) ([]string, error)

func (t toolSearchFunc) Search(ctx context.Context, query string, candidates ToolDirectory) ([]string, error) {
	return t(ctx, query, candidates)
}

func TestLiveAndReplayedSearchAdmitTheSameMatches(t *testing.T) {
	manifest := toolManifest{entries: map[string]toolManifestEntry{chat.ToolSearchName: {project: discoveryFromSearch}}}
	var candidates []ToolCandidate
	var names []string
	for i := range maxSearchNames + 1 {
		name := fmt.Sprintf("tool_%059d", i)
		candidates = append(candidates, ToolCandidate{Name: name})
		names = append(names, name)
		manifest.entries[name] = toolManifestEntry{loading: chat.ToolLoadingDeferred}
	}
	directory := mustValue(NewToolDirectory(candidates))
	for _, tc := range []struct {
		name  string
		hits  []string
		valid bool
	}{
		{"miss", []string{}, true},
		{"full", names[:maxSearchNames], true},
		{"too many", names, false},
		{"duplicate", []string{names[0], names[0]}, false},
		{"outside scope", []string{"other"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			searcher := toolSearchFunc(func(context.Context, string, ToolDirectory) ([]string, error) {
				return tc.hits, nil
			})
			live, err := searchCatalog(t.Context(), "find", searcher, directory)
			if (err == nil) != tc.valid || tc.valid && (live.Loaded == nil || !slices.Equal(live.Loaded, tc.hits)) {
				t.Fatalf("live search returned %+v, %v", live, err)
			}
			recorded := chat.ToolDiscoveryResult{Loaded: tc.hits}
			output := tool.Output{Details: mustValue(jsonv2.Marshal(recorded))}
			err = manifest.validateProjection(chat.ToolSearchName, output, &recorded, "")
			if (err == nil) != tc.valid || err != nil && !errors.Is(err, ErrInvalidProtocol) {
				t.Fatalf("replayed search returned %v", err)
			}
		})
	}
	for _, details := range []string{`{}`, `{"loaded":null}`} {
		if _, err := discoveryFromSearch(tool.Output{Details: []byte(details)}); err == nil {
			t.Fatalf("implicit miss accepted: %s", details)
		}
	}
}

func TestRecoveringSearchRequiresTheRecordedDiscoveryWithoutExecutingAgain(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{})
	var searches, calls atomic.Int32
	target := scriptTool{name: "hidden", direct: true, invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		calls.Add(1)
		return tool.Result{Output: tool.NewTextOutput("done")}, nil
	}}
	tools := mustValue(NewToolSet(ToolSetConfig{
		Entries: []ToolEntry{{Tool: target, Loading: chat.ToolLoadingDeferred}},
		Discovery: DiscoveryConfig{Searcher: toolSearchFunc(func(context.Context, string, ToolDirectory) ([]string, error) {
			searches.Add(1)
			return nil, errors.New("search response acknowledgment was lost")
		})},
	}))
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		if len(request.Messages) == 1 {
			return callResponse(chat.ToolCall{ID: "search", Name: chat.ToolSearchName, Arguments: `{"query":"find reports"}`}), nil
		}
		result := request.Messages[len(request.Messages)-1].Parts[0].ToolResult
		if result == nil || result.Discovery == nil || !slices.Equal(result.Discovery.Loaded, []string{"hidden"}) {
			return nil, errors.New("missing confirmed search")
		}
		return callResponse(requested("hidden", "then-read")), nil
	})
	program := compileTest(t, runtime, Config{Tools: tools, Model: CallModel(model)})
	handle := startInteraction(t, runtime, program)
	var request run.EffectRequest
	awaitInspection(t, runtime, handle.ID(), func(view run.TreeInspection) bool {
		process, _ := view.Process(handle.ID())
		if len(process.PendingEffects) != 1 || process.PendingEffects[0].Outcome.Status() != run.SettlementStatusUnknown {
			return false
		}
		request = process.PendingEffects[0].Request
		return true
	})
	result := tool.Result{Output: mustValue(tool.NewJSONOutput([]byte(`{"loaded":["hidden"]}`)))}
	inconsistent := mustValue(toolDispatchResult{
		Completion: new(succeededCallResult(result.Output)), AdvertisementFailure: "search projection failed",
	}.settlement())
	log := mustValue(runtime.History(t.Context(), handle.ID()))
	projector := mustValue(NewHistoryProjector(program))
	if _, err := projector.Project(historyWithOutcome(t, log, request.ID(), inconsistent)); !errors.Is(err, ErrInvalidProtocol) {
		t.Errorf("history accepted an unsupported failure: %v", err)
	}
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), inconsistent); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("resolution accepted an unsupported failure: %v", err)
	}
	settlement := mustValue(SettleToolResult(program, request, result, ResultSucceeded))
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), settlement); err != nil {
		t.Fatal(err)
	}
	output := awaitOutput(t, handle)
	if len(output.DirectToolResults) != 1 || searches.Load() != 1 || calls.Load() != 1 {
		t.Fatalf("recovery produced %+v after %d searches and %d tool calls", output, searches.Load(), calls.Load())
	}
}

func TestPortableModelRecoveryRejectsForeignOrUndeliverableEvidence(t *testing.T) {
	store := run.NewMemoryStore()
	runtime := conformancetest.Runtime(t, run.Config{Store: store})
	var calls atomic.Int32
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		calls.Add(1)
		return nil, errors.New("model receipt was lost")
	})
	program := compileTest(t, runtime, Config{Model: CallModel(model), MaxResponseBytes: 512})
	handle := startInteraction(t, runtime, program)
	var request run.EffectRequest
	awaitInspection(t, runtime, handle.ID(), func(view run.TreeInspection) bool {
		process, _ := view.Process(handle.ID())
		if len(process.PendingEffects) == 1 && process.PendingEffects[0].Outcome.Status() == run.SettlementStatusUnknown {
			request = process.PendingEffects[0].Request
			return true
		}
		return false
	})
	if _, err := SettleToolResult(program, request, tool.Result{}, ResultSucceeded); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatal("model effect accepted a tool result", err)
	}
	for _, row := range []struct {
		response *chat.Response
		failure  error
	}{
		{nil, ErrInvalidProtocol},
		{&chat.Response{}, ErrInvalidProtocol},
		{finalResponse(strings.Repeat("x", 513)), ErrModelResponseTooLarge},
	} {
		if settlement, err := SettleModelResult(program, request, row.response); !errors.Is(err, row.failure) || settlement.Valid() {
			t.Fatal("invalid or oversized model evidence became deliverable", err)
		}
	}
	foreign := compileTest(t, runtime, Config{Model: CallModel(model), MaxResponseBytes: 1024})
	for candidate, want := range map[*run.Program[Input, Output]]error{{}: run.ErrInvalidProgram, &foreign: ErrInvalidProtocol} {
		if settlement, err := SettleModelResult(*candidate, request, finalResponse("done")); !errors.Is(err, want) || settlement.Valid() {
			t.Fatal("model recovery did not enforce exact configuration", err)
		}
		if settlement, err := SettlePreparedContext(*candidate, request, PreparedContext{Messages: testInput().Messages}); !errors.Is(err, want) || settlement.Valid() {
			t.Fatal("context recovery did not enforce exact configuration", err)
		}
	}
	response := finalResponse("verified")
	settlement := mustValue(SettleModelResult(program, request, response))
	response.Message.Parts[0].Text = "changed after validation"
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), settlement); err != nil {
		t.Fatal(err)
	}
	if output := awaitOutput(t, handle); calls.Load() != 1 || output.ModelResponse.Text() != "verified" {
		t.Fatal("model recovery repeated work or retained caller mutation")
	}
}

func TestUnknownCallResolvesToHostClassifiedFailure(t *testing.T) {
	for _, row := range []struct {
		name    string
		model   chat.Model
		toolErr error
	}{
		{name: "model", model: chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			return nil, errors.New("provider outcome unknown")
		})},
		{name: "tool", model: chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			return callResponse(requested("write", "call")), nil
		}), toolErr: errors.New("write receipt lost")},
	} {
		t.Run(row.name, func(t *testing.T) {
			store := run.NewMemoryStore()
			runtime := conformancetest.Runtime(t, run.Config{Store: store})
			tools := toolSetTest(t, scriptTool{name: "write", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
				return tool.Result{}, row.toolErr
			}})
			program := compileTest(t, runtime, Config{Tools: tools, Model: CallModel(row.model)})
			handle := startInteraction(t, runtime, program)
			var request run.EffectRequest
			awaitInspection(t, runtime, handle.ID(), func(view run.TreeInspection) bool {
				process, _ := view.Process(handle.ID())
				if len(process.PendingEffects) == 1 && process.PendingEffects[0].Outcome.Status() == run.SettlementStatusUnknown {
					request = process.PendingEffects[0].Request
					return true
				}
				return false
			})
			classification := run.NewFailureClassification(run.FailureKindExternal, "host.quota_exhausted")
			failure := mustValue(run.NewFailure(classification.Kind(), classification.Code(), "quota exhausted"))
			if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), mustValue(run.NewFailedSettlement(failure, run.Payload{}))); err != nil {
				t.Fatal(err)
			}
			result := mustValue(handle.Await(t.Context()))
			terminal, failed := result.Termination().Failure()
			if !failed || terminal.Classification() != classification || terminal.Message() != "quota exhausted" {
				t.Fatalf("termination=%+v", result.Termination())
			}
		})
	}
}

func TestRawPreparationResolutionUsesTheFrozenRequest(t *testing.T) {
	runtime := conformancetest.Runtime(t, run.Config{Store: run.NewMemoryStore()})
	original := testInput()
	original.Messages = append(original.Messages,
		chat.NewAssistantMessage(chat.NewToolCallPart(requested("lookup", "old"))),
		chat.NewToolMessage(chat.ToolResult{ID: "old", Name: "lookup", Output: tool.NewTextOutput("old result")}),
	)
	var calls atomic.Int32
	program := compileTest(t, runtime, Config{
		Revision: "pruned-input",
		ContextPolicy: func(request *chat.Request) ([]chat.Message, error) {
			return request.Messages[:1], nil
		},
		ContextPreparer: contextPreparerFunc(func(context.Context, ContextInvocation) (PreparedContext, error) {
			return PreparedContext{}, errors.New("lost preparation")
		}),
		Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			calls.Add(1)
			return finalResponse("finished"), nil
		})),
	})
	handle := mustValue(runtime.Start(t.Context(), program, run.StartRequest[Input]{
		ID: run.StartID{Scope: "test", Key: "frozen-preparation"}, Input: original,
	}))
	var request run.EffectRequest
	awaitInspection(t, runtime, handle.ID(), func(view run.TreeInspection) bool {
		proc, _ := view.Process(handle.ID())
		if len(proc.PendingEffects) != 1 || proc.PendingEffects[0].Outcome.Status() != run.SettlementStatusUnknown {
			return false
		}
		request = proc.PendingEffects[0].Request
		return true
	})
	forged := mustValue((resultEnvelope{Prepared: &preparedRecord{Context: &messageChange{Messages: original.Messages}}}).settlement())
	before := mustValue(runtime.History(t.Context(), handle.ID()))
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), forged); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("reintroduced pruned exchange: %v", err)
	}
	sent := mustValue((resultEnvelope{Prepared: &preparedRecord{Context: &messageChange{Keep: 1}, Request: &requestChange{messageChange: messageChange{Keep: 1, Messages: original.Messages[1:]}}}}).settlement())
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), sent); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("sent request reintroduced pruned exchange: %v", err)
	}
	after := mustValue(runtime.History(t.Context(), handle.ID()))
	if len(before.Entries) != len(after.Entries) || calls.Load() != 0 {
		t.Fatal("rejected resolution advanced history or called the model")
	}
	projector := mustValue(NewHistoryProjector(program))
	if _, err := projector.Project(historyWithOutcome(t, after, request.ID(), sent)); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("history admitted pruned exchange in sent request: %v", err)
	}
	archived := historyWithOutcome(t, after, request.ID(), forged)
	if _, err := projector.Project(archived); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("history admitted removed exchange: %v", err)
	}
	store := run.NewMemoryStore()
	records := make([]run.Record, len(archived.Entries))
	for i, entry := range archived.Entries {
		records[i] = entry.Record
	}
	if err := store.Append(t.Context(), mustValue(run.NewBatch(archived.Root, 0, 0, records...))); err != nil {
		t.Fatal(err)
	}
	replacement := conformancetest.Runtime(t, run.Config{Store: store})
	if _, err := replacement.Recover(t.Context(), program, handle.ID()); !errors.Is(err, chat.ErrContextReplay) {
		t.Fatalf("recovery admitted removed exchange: %v", err)
	}
	correct := mustValue(SettlePreparedContext(program, request, PreparedContext{Messages: original.Messages[:1]}))
	if err := handle.ResolveUnknownEffect(t.Context(), request.ID(), correct); err != nil {
		t.Fatal(err)
	}
	if output := awaitOutput(t, handle); output.ModelResponse.Text() != "finished" || calls.Load() != 1 {
		t.Fatal("correct resolution did not complete the original effect")
	}
}

// Archived logs can predate resolution admission. Exercise their independent read boundary.
func historyWithOutcome(t *testing.T, history run.Log, id run.EffectID, outcome run.Settlement) run.Log {
	t.Helper()
	for _, entry := range history.Entries {
		if settled, ok := entry.Record.(run.EffectSettled); ok && settled.ID == id && settled.Outcome.Status() == run.SettlementStatusUnknown {
			settled.Outcome = outcome
			history.Entries = append(slices.Clip(history.Entries), run.Entry{
				LSN: history.Head() + 1, Epoch: history.Epoch(), Record: settled,
			})
			return history
		}
	}
	t.Fatalf("missing pending effect %v", id)
	return run.Log{}
}
