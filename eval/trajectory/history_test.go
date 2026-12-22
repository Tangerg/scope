package trajectory_test

import (
	"context"
	"errors"
	"iter"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/eval/trajectory"
)

func TestHistoryRetainsTerminalRecoveryActivations(t *testing.T) {
	store := run.NewMemoryStore()
	model := &fixtureInteractionClient{usage: &chat.Usage{InputTokens: 3, OutputTokens: 2}}
	handle, original, program := startInteraction(t, model, []tool.Tool{fixtureWeatherTool{}}, store)
	if _, err := handle.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	before := captureInteraction(t, original, handle.ID())
	if err := original.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	replacement := newRuntime(t, store)
	recovered, err := replacement.Recover(t.Context(), program, handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	after := captureInteraction(t, replacement, recovered.ID())
	log, err := after.Log()
	if err != nil {
		t.Fatal(err)
	}
	head, err := replacement.Inspect(t.Context(), recovered.ID())
	if err != nil || log.Head() != head.Head || !after.HistoryComplete() {
		t.Fatalf("terminal recovery was not fully captured: log=%d head=%d complete=%t error=%v", log.Head(), head.Head, after.HistoryComplete(), err)
	}
	beforeDigest, err := before.BehaviorDigest(rawOutputProjection)
	if err != nil {
		t.Fatal(err)
	}
	afterDigest, err := after.BehaviorDigest(rawOutputProjection)
	if err != nil || afterDigest != beforeDigest || after.RootUsage() != before.RootUsage() {
		t.Fatalf("writer activation changed committed behavior or usage: error=%v", err)
	}
	if model.calls.Load() != 2 || len(after.ModelCalls()) != 2 || len(after.ToolCalls()) != 1 {
		t.Fatal("terminal recovery repeated effects or lost retained calls")
	}
}

func TestBackwardWallClockCannotProduceAnElapsedMeasurement(t *testing.T) {
	actual := runTrajectory(t)
	config := trajectoryConfig(t, actual)
	first := config.Log.Entries[0].Record.(run.Started)
	first.At = first.At.Add(time.Hour)
	config.Log.Entries[0].Record = first
	changed, err := trajectory.New(config)
	if err != nil {
		t.Fatal(err)
	}
	if _, known := changed.Elapsed(); known {
		t.Fatal("backward clock became a duration")
	}
	firstDigest, err := actual.BehaviorDigest(rawOutputProjection)
	if err != nil {
		t.Fatal(err)
	}
	secondDigest, err := changed.BehaviorDigest(rawOutputProjection)
	if err != nil || firstDigest != secondDigest {
		t.Fatal("clock changed semantic behavior", err)
	}
	if _, err := (trajectory.Evaluator{}).Evaluate(t.Context(), trajectory.Sample{Actual: changed, Expected: trajectory.Expectation{Status: run.StatusCompleted, Limits: trajectory.Limits{Elapsed: new(time.Hour)}}}); !errors.Is(err, trajectory.ErrIncompleteRecording) {
		t.Fatal("unknown duration became a verdict", err)
	}
}

func TestInvalidSemanticSettlementIsRejectedWithoutAlternativeDecoding(t *testing.T) {
	actual := coveredInteraction(t)
	config := trajectoryConfig(t, actual)
	target := actual.ToolCalls()[0].EffectID
	for index, entry := range config.Log.Entries {
		settled, ok := entry.Record.(run.EffectSettled)
		if !ok || settled.ID != target {
			continue
		}
		other, err := run.EncodePayload(map[string]bool{"other_protocol": true})
		if err != nil {
			t.Fatal(err)
		}
		outcome, err := run.NewSettlement(run.SettlementStatusSucceeded, other)
		if err != nil {
			t.Fatal(err)
		}
		settled.Outcome = outcome
		config.Log.Entries[index].Record = settled
		break
	}
	if _, err := trajectory.New(config); !errors.Is(err, trajectory.ErrInvalidTrajectory) {
		t.Fatal("malformed interaction result admitted", err)
	}
}

type snapshotReadStore struct {
	*run.MemoryStore
	duringRead func()
}

func (s *snapshotReadStore) Read(ctx context.Context, root run.ProcessID, after run.LSN) iter.Seq2[run.Entry, error] {
	return func(yield func(run.Entry, error) bool) {
		for entry, err := range s.MemoryStore.Read(ctx, root, after) {
			if s.duringRead != nil {
				next := s.duringRead
				s.duringRead = nil
				next()
			}
			if !yield(entry, err) {
				return
			}
		}
	}
}

func TestHistoryExportsOneSnapshotWhileTheRootCompletes(t *testing.T) {
	store := &snapshotReadStore{MemoryStore: run.NewMemoryStore()}
	entered, release := make(chan struct{}), make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	model := chat.ModelFunc(func(ctx context.Context, _ *chat.Request) (*chat.Response, error) {
		close(entered)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-release:
		}
		return completedResponse("answer", &chat.Usage{InputTokens: 2}), nil
	})
	handle, runtime, _ := startInteraction(t, model, nil, store)
	<-entered
	first := captureInteraction(t, runtime, handle.ID())
	store.duringRead = func() {
		close(release)
		if _, err := handle.Await(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	during := captureInteraction(t, runtime, handle.ID())
	firstLog, err := first.Log()
	if err != nil {
		t.Fatal(err)
	}
	duringLog, err := during.Log()
	if err != nil {
		t.Fatal(err)
	}
	if during.HistoryComplete() || duringLog.Head() != firstLog.Head() || len(during.ModelCalls()) != 1 || during.ModelCalls()[0].Settlement != nil {
		t.Fatal("a commit during export changed its snapshot")
	}
	after := captureInteraction(t, runtime, handle.ID())
	if !after.HistoryComplete() || len(after.ModelCalls()) != 1 || after.ModelCalls()[0].Settlement == nil {
		t.Fatal("the following export lost the committed result")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if log, err := runtime.History(canceled, handle.ID()); !errors.Is(err, context.Canceled) || log.Head() != 0 {
		t.Fatalf("canceled export returned head %d and error %v", log.Head(), err)
	}
}
