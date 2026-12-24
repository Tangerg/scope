package agent_test

import (
	"errors"
	"fmt"
	"testing"

	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/Tangerg/scope/agent/run"
)

func TestObservationRejectsInvalidRecordsBeforeProjection(t *testing.T) {
	root, err := run.ParseProcessID("observed-tree")
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []run.Record{
		nil, (*run.Started)(nil), run.Started{}, run.Spawned{}, run.Activated{}, run.SignalAdmitted{}, run.Stepped{},
		run.ChildCanceled{}, run.EffectSettled{}, run.Exited{}, run.Checkpoint{}, run.ControlRequested{}, run.ExecutionFailed{},
	} {
		t.Run(fmt.Sprintf("%T", record), func(t *testing.T) {
			harness := newObserverHarness(t)
			const after run.LSN = 7
			entry := run.Entry{LSN: after + 1, Epoch: 1, Record: record}
			cursor, observeErr := harness.observer.Consume(t.Context(), recordedSource{entry}, root, after)
			if cursor != after || !errors.Is(observeErr, run.ErrInvalidLog) {
				t.Errorf("invalid record advanced the cursor: cursor=%d error=%v", cursor, observeErr)
			}
			assertNoProjectedTelemetry(t, harness)
		})
	}
}

func TestObservationRejectsForeignTreeFactsBeforeProjection(t *testing.T) {
	fixture := newObserverHarness(t)
	_, handle, store := observedExecution(t, fixture)
	log, _, err := store.Load(t.Context(), handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	root, err := run.ParseProcessID("another-tree")
	if err != nil {
		t.Fatal(err)
	}
	var records []run.Record
	var started run.Started
	var exited run.Exited
	for _, entry := range log.Entries {
		switch record := entry.Record.(type) {
		case run.Activated:
			continue
		case run.Started:
			started = record
		case run.Exited:
			exited = record
		}
		records = append(records, entry.Record)
	}
	signalID, err := run.ParseSignalID("observation")
	if err != nil {
		t.Fatal(err)
	}
	failure := run.NewFailureClassification(run.FailureKindExecution, "test.failure").Failure("failed")
	signal, err := run.NewSignal(run.SignalConfig{ID: signalID, Payload: started.Input})
	if err != nil {
		t.Fatal(err)
	}
	records = append(records,
		run.SignalAdmitted{Process: started.Process, Signal: signal, At: started.At},
		run.ControlRequested{Process: started.Process, Kind: run.ControlKindCancel, Reason: "stop", At: started.At},
		run.ExecutionFailed{Process: started.Process, Failure: failure, At: started.At},
		run.Checkpoint{StartedProcesses: 1, Processes: []run.ProcessCheckpoint{{Started: started, Terminal: exited.Termination, ExitedAt: exited.At}}},
	)
	for _, record := range records {
		t.Run(fmt.Sprintf("%T", record), func(t *testing.T) {
			if _, _, encodeErr := run.EncodeRecord(record); encodeErr != nil {
				t.Fatalf("foreign-tree fixture is not a valid record: %v", encodeErr)
			}
			harness := newObserverHarness(t)
			const after run.LSN = 7
			entry := run.Entry{LSN: after + 1, Epoch: 1, Record: record}
			cursor, observeErr := harness.observer.Consume(t.Context(), recordedSource{entry}, root, after)
			if cursor != after || !errors.Is(observeErr, run.ErrInvalidLog) {
				t.Errorf("foreign fact advanced the cursor: cursor=%d error=%v", cursor, observeErr)
			}
			assertNoProjectedTelemetry(t, harness)
		})
	}
}

func assertNoProjectedTelemetry(t *testing.T, harness observerHarness) {
	t.Helper()
	if spans := harness.spans.Ended(); len(spans) != 0 {
		t.Errorf("rejected record created or ended spans: %d", len(spans))
	}
	var observed metricdata.ResourceMetrics
	if err := harness.metrics.Collect(t.Context(), &observed); err != nil {
		t.Fatal(err)
	}
	for _, scope := range observed.ScopeMetrics {
		if len(scope.Metrics) != 0 {
			t.Errorf("rejected record changed metrics: %+v", scope.Metrics)
		}
	}
}
