package trajectory_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/eval/trajectory"
)

type meteredPreparer struct{}

func (meteredPreparer) PreparationTrigger() func(uint64, *chat.Request) bool {
	return func(uint64, *chat.Request) bool { return true }
}

func (meteredPreparer) PrepareContext(ctx context.Context, call interaction.ContextInvocation) (interaction.PreparedContext, error) {
	request := call.Request()
	entry := metering.Receipt{ID: "summary-fixture", Source: metering.Summary, Counts: metering.Counts{Input: metering.Reported(14), Output: metering.Reported(3)}}
	for range 2 {
		if err := metering.FromContext(ctx).Record(entry); err != nil {
			return interaction.PreparedContext{}, err
		}
	}
	return interaction.PreparedContext{Messages: request.Messages}, nil
}

func TestUsageReportRetainsAuxiliaryEvidenceWhenGenerationFails(t *testing.T) {
	runtime, err := run.New(t.Context(), run.Config{Build: "usage-fixture", Store: run.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	program, err := interaction.Compile(runtime.Compiler(), interaction.Config{
		Name: "metered", Description: "Verify receipt evidence after failure.", Revision: "fixture-preparer",
		ContextPreparer: meteredPreparer{},
		Model: interaction.CallModel(chat.ModelFunc(func(ctx context.Context, _ *chat.Request) (*chat.Response, error) {
			if recordErr := metering.FromContext(ctx).Record(metering.Receipt{ID: "judge", Source: metering.Decision, Counts: metering.Counts{Input: metering.Reported(5), Output: metering.Reported(0)}}); recordErr != nil {
				return nil, recordErr
			}
			return nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: errors.New("definite provider failure without token evidence")}
		})),
	})
	if err != nil {
		t.Fatal(err)
	}
	handle, err := runtime.Start(t.Context(), program, run.StartRequest[interaction.Input]{
		ID:    run.StartID{Scope: "usage", Key: "fixture"},
		Input: interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("Please summarize."))}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, awaitErr := handle.Await(t.Context()); awaitErr != nil {
		t.Fatal(awaitErr)
	}
	log, err := runtime.History(t.Context(), handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	record, err := trajectory.New(trajectory.Config{Log: log, Coverage: &trajectory.Coverage{Interactions: []run.ProgramRef{program.ProgramRef()}}})
	if err != nil {
		t.Fatal(err)
	}
	report, err := record.UsageReport()
	if err != nil || report.KnownTokens != 22 || report.Missing != 1 || len(report.Entries) != 3 || report.Entries[0].Receipt.Source != metering.Summary {
		t.Fatalf("report = %+v, %v", report, err)
	}
	if generation, judge := report.Entries[1], report.Entries[2]; generation.Receipt.Source != metering.Generation || judge.Receipt.Source != metering.Decision || generation.EffectID != judge.EffectID {
		t.Fatalf("decision receipt lost its originating model effect: %+v", report.Entries)
	}
	calls := record.ModelCalls()
	if len(calls) != 1 || calls[0].Settlement == nil || len(calls[0].Settlement.Receipts) != 1 {
		t.Fatal("model projection lost its auxiliary decision")
	}
	calls[0].Settlement.Receipts[0].Counts.Input = metering.Reported(0)
	if record.ModelCalls()[0].Settlement.Receipts[0].Counts.Input != metering.Reported(5) {
		t.Fatal("model projection exposed a mutable receipt")
	}
	if _, err := record.TotalTokens(); !errors.Is(err, trajectory.ErrIncompleteRecording) {
		t.Fatalf("unknown generation became a proven zero: %v", err)
	}
}

type meteredWeather struct{ calls atomic.Int32 }

func (*meteredWeather) Definition() tool.Definition {
	definition := (fixtureWeatherTool{}).Definition()
	definition.Effect = tool.EffectIdempotent
	return definition
}

func (m *meteredWeather) Call(ctx context.Context, request tool.Invocation) (tool.Result, error) {
	attempt := m.calls.Add(1)
	for _, id := range []string{"shared", fmt.Sprintf("attempt-%d", attempt)} {
		receipt := metering.Receipt{ID: id, Source: metering.Retrieval, Counts: metering.Counts{Input: metering.Reported(3), Output: metering.Reported(0), CacheRead: metering.Reported(1)}}
		if err := metering.FromContext(ctx).Record(receipt); err != nil {
			return tool.Result{}, err
		}
	}
	if attempt == 1 {
		return (uncertainWeatherTool{}).Call(ctx, request)
	}
	return (fixtureWeatherTool{}).Call(ctx, request)
}

func TestReplayedToolBillsEachReceiptOnceAndKeepsAttemptsDetached(t *testing.T) {
	weather := new(meteredWeather)
	model := &fixtureInteractionClient{usage: &chat.Usage{OutputTokens: 1}}
	handle, runtime, _ := startInteraction(t, model, []tool.Tool{weather}, run.NewMemoryStore())
	pending := awaitUnknown(t, runtime, handle.ID())
	first := captureInteraction(t, runtime, handle.ID())
	if err := handle.ReplayUnknownEffect(t.Context(), pending.Request.ID()); err != nil {
		t.Fatal(err)
	}
	if _, err := handle.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	completed := captureInteraction(t, runtime, handle.ID())
	if weather.calls.Load() != 2 {
		t.Fatal("expected two tool attempts")
	}
	for i, record := range []trajectory.Trajectory{first, completed} {
		calls := record.ToolCalls()
		if len(calls) != 1 || calls[0].Settlement == nil {
			t.Fatalf("attempt %d lost its call", i+1)
		}
		receipts := calls[0].Settlement.Receipts
		if len(receipts) != 2 || receipts[0].ID != fmt.Sprintf("attempt-%d", i+1) || receipts[1].ID != "shared" {
			t.Fatalf("wrong receipt set for attempt %d: %+v", i+1, receipts)
		}
		receipts[0].Counts.CacheRead = metering.Reported(2)
		receipts[1] = metering.Receipt{}
		again := record.ToolCalls()[0].Settlement.Receipts
		if again[0].Counts.CacheRead != metering.Reported(1) || again[1].ID != "shared" {
			t.Fatal("mutating a tool call changed its trajectory")
		}
	}
	report, err := completed.UsageReport()
	if err != nil || report.KnownTokens != 11 || report.Missing != 0 || len(report.Entries) != 5 {
		t.Fatalf("incorrect charges: %+v, %v", report, err)
	}
	for i := range report.Entries {
		entry := &report.Entries[i]
		if entry.Receipt.Source == metering.Retrieval && entry.EffectID != pending.Request.ID() {
			t.Fatal("receipt moved to another effect")
		}
		entry.Receipt.Counts.Input = metering.Reported(99)
	}
	again, err := completed.UsageReport()
	if err != nil || len(again.Entries) != len(report.Entries) {
		t.Fatalf("read report again: %+v, %v", again, err)
	}
	for _, entry := range again.Entries {
		if entry.Receipt.Counts.Input == metering.Reported(99) {
			t.Fatal("usage report retained a caller's edit")
		}
	}
	if count, err := completed.TotalTokens(); err != nil || count != 11 {
		t.Fatalf("report mutated retained cost: %d, %v", count, err)
	}
}
