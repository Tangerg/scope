package runtest

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

type holdChildAcknowledgement struct {
	run.Store
	committed chan run.ProcessID
	resume    chan struct{}
}

func (h *holdChildAcknowledgement) Append(ctx context.Context, batch run.Batch) error {
	if err := h.Store.Append(ctx, batch); err != nil {
		return err
	}
	for _, entry := range batch.Entries() {
		if start, ok := entry.Record.(run.Started); ok && start.Process.Depth() == 2 {
			h.committed <- start.Process
			select {
			case <-h.resume:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	return nil
}

func TestCancellationOfCommittedDescendantSurvivesReplay(t *testing.T) {
	for _, test := range []struct {
		name, id, reason string
		cascade          bool
	}{
		{"committed before acknowledgement", "first-command", "stop", false},
		{"same diagnostic, separate command", "second-command", "stop", true},
		{"reworded diagnostic", "second-command", "leave this conversation", true},
	} {
		t.Run(test.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), conformanceTimeout)
			defer cancel()
			store := &holdChildAcknowledgement{Store: run.NewMemoryStore(), committed: make(chan run.ProcessID, 1), resume: make(chan struct{})}
			resume := sync.OnceFunc(func() { close(store.resume) })
			defer resume()
			runtime, program := childRuntime(t, run.Config{Store: store}, childScenario{Depth: 2, Wait: true})
			handle, err := runtime.Start(ctx, program, run.StartRequest[run.Payload]{ID: run.StartID{Scope: "runtest", Key: "cancel"}, Input: conformanceInput(t)})
			if err != nil {
				t.Fatal(err)
			}
			var child run.ProcessID
			select {
			case child = <-store.committed:
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			if _, visible := runtime.Process(child); visible {
				t.Fatal("unacknowledged child already has a live handle")
			}
			foreign, err := run.ParseProcessID("foreign/root")
			if err != nil {
				t.Fatal(err)
			}
			if cancelErr := handle.Cancel(ctx, run.Cancellation{Target: foreign, Reason: test.reason}); !errors.Is(cancelErr, run.ErrInvalidProcessControl) {
				t.Fatalf("foreign target: %v", cancelErr)
			}
			target := child
			if test.cascade {
				target, _ = child.Parent()
			}
			done := make(chan error, 1)
			go func() {
				done <- handle.Cancel(ctx, run.Cancellation{Target: target, Reason: test.reason, CorrelationID: test.id})
			}()
			resume()
			if cancelErr := <-done; cancelErr != nil {
				t.Fatal(cancelErr)
			}
			_, err = handle.Await(ctx)
			if err != nil {
				t.Fatal(err)
			}
			log := loadStoreLog(t, store, handle.ID())
			seen := make(map[run.ProcessID]bool)
			for _, entry := range log.Entries {
				raw, ok := entry.Record.(run.Exited)
				if !ok || !target.Contains(raw.Process) {
					continue
				}
				kind, data, err := run.EncodeRecord(raw)
				if err != nil {
					t.Fatal(err)
				}
				record, err := run.DecodeRecord(kind, data)
				if err != nil {
					t.Fatal(err)
				}
				exit := record.(run.Exited)
				if exit.Termination.Status() != run.StatusCanceled || exit.Termination.Reason() != test.reason || exit.Termination.CorrelationID() != test.id {
					t.Fatalf("wrong termination of %s: %s / %q / %q", exit.Process, exit.Termination.Status(), exit.Termination.Reason(), exit.Termination.CorrelationID())
				}
				seen[exit.Process] = true
			}
			if !seen[target] || !seen[child] {
				t.Fatalf("missing cancellation: %v", seen)
			}
		})
	}
}
