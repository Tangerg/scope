package trajectory_test

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
	"github.com/Tangerg/scope/eval/trajectory"
)

type meteredPreparer struct{}

func (meteredPreparer) PreparationTrigger() func(uint64, *chat.Request) bool {
	return func(uint64, *chat.Request) bool { return true }
}

func (meteredPreparer) PrepareContext(ctx context.Context, invocation interaction.ContextInvocation) (interaction.PreparedContext, error) {
	request := invocation.Request()
	entry := metering.Receipt{ID: "summary-fixture", Source: metering.Summary, Tokens: &chat.Usage{InputTokens: 14, OutputTokens: 3}}
	for range 2 {
		if err := metering.Record(ctx, entry); err != nil {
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
			if recordErr := metering.Record(ctx, metering.Receipt{ID: "judge", Source: metering.Decision, Tokens: &chat.Usage{InputTokens: 5}}); recordErr != nil {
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
	if _, err := record.TotalTokens(); !errors.Is(err, trajectory.ErrIncompleteRecording) {
		t.Fatalf("unknown generation became a proven zero: %v", err)
	}
}
