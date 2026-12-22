package run

import (
	"context"
	"fmt"
	"runtime"
	"strings"
	"testing"
	"weak"
)

func TestInboxSnapshotsTheSourceAndStopsAtTheRequestedMessage(t *testing.T) {
	first := must(NewSignal(SignalConfig{ID: must(ParseSignalID("first")), Payload: must(EncodePayload(1))}))
	second := must(NewSignal(SignalConfig{ID: must(ParseSignalID("second")), Payload: must(EncodePayload(2))}))
	source := []Message{first, second}
	inbox := must(NewInbox(source...))
	source[0], source[1] = source[1], source[0]
	if inbox.Len() != 2 || !inbox.At(1).(Signal).equal(second) {
		t.Fatal("source mutation changed the inbox")
	}
	calls := 0
	for index, message := range inbox.All {
		calls++
		if index != 0 || !message.(Signal).equal(first) {
			t.Fatalf("first message: %d, %v", index, message)
		}
		break
	}
	if calls != 1 {
		t.Fatalf("visited %d messages", calls)
	}
}

func TestLiveDeliveryAndReplayKeepTheSamePrefix(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	rt := kernelRuntime(t, Config{})
	offered := make(chan Turn, 2)
	resume := make(chan struct{})
	definition := &boundaryDefinition{descriptor: kernelDescriptor(t, "test.delivery"), step: func(ctx context.Context, turn Turn) (Transition, error) {
		if turn.Step <= 2 {
			offered <- turn
			select {
			case <-resume:
			case <-ctx.Done():
				return Transition{}, ctx.Err()
			}
		}
		if turn.Step == 1 {
			return Continue(0)
		}
		if turn.Messages.Len() == 1 {
			return Complete(1, turn.Messages.At(0).(Signal).Payload())
		}
		return Continue(1)
	}}
	program := must(rt.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "one"}))
	handle := must(rt.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	receive := func() Inbox {
		t.Helper()
		select {
		case turn := <-offered:
			return turn.Messages
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return Inbox{}
		}
	}
	deliver := func(start, end int) Inbox {
		t.Helper()
		window := receive()
		var batch []Signal
		for i := start; i < end; i++ {
			batch = append(batch, must(NewSignal(SignalConfig{ID: must(ParseSignalID(fmt.Sprintf("signal-%d", i))), Payload: must(EncodePayload(i))})))
		}
		if accepted, err := handle.DeliverSignals(ctx, batch...); err != nil || !accepted {
			t.Fatalf("signal delivery: %t, %v", accepted, err)
		}
		return window
	}
	first := deliver(1, 6)
	select {
	case resume <- struct{}{}:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	second := deliver(6, 9)
	close(resume)
	if output := must(must(handle.Await(ctx)).Output()); output != 8 {
		t.Fatalf("last signal = %d", output)
	}
	history := must(rt.History(ctx, handle.ID()))
	var consumed []Inbox
	if _, err := history.Walk(func(entry Entry, inbox Inbox) error {
		if inbox.Len() != 0 {
			consumed = append(consumed, inbox)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := restoreTree(ctx, rt.config.ProgramResolver, program.Erase(), history); err != nil {
		t.Fatal(err)
	}
	if first.Len() != 0 || receive().Len() != 0 {
		t.Fatal("first step observed a later signal")
	}
	for _, window := range []Inbox{second, receive()} {
		if window.Len() != 5 {
			t.Fatalf("second step received %d signals", window.Len())
		}
		for index, message := range window.All {
			if must(message.(Signal).Payload().Decode[int]()) != index+1 {
				t.Fatal("retained delivery changed")
			}
		}
	}
	if len(consumed) != 8 {
		t.Fatalf("walk consumed %d signals", len(consumed))
	}
	for index, window := range consumed {
		if window.Len() != 1 || must(window.At(0).(Signal).Payload().Decode[int]()) != index+1 {
			t.Fatal("retained visitor window changed")
		}
	}
}

func TestCheckpointForksAppendIndependently(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	tree := must(log.fold(nil))
	for _, id := range []string{"a", "b", "c"} {
		message := SignalAdmitted{Process: log.Root, Signal: must(NewSignal(SignalConfig{ID: must(ParseSignalID(id)), Payload: started.Input})), At: started.At}
		if _, err := tree.fold(Entry{LSN: tree.head + 1, Epoch: tree.epoch, Record: message}); err != nil {
			t.Fatal(err)
		}
	}
	capture := tree.rootProcess.materialize(ExecutionState{})
	cut := Log{Root: log.Root, Entries: []Entry{{LSN: tree.head + 1, Epoch: tree.epoch, Record: Checkpoint{Processes: []ProcessCheckpoint{capture}}}}}
	left, right := must(cut.fold(nil)), must(cut.fold(nil))
	for index, branch := range []*treeState{left, right} {
		signal := must(NewSignal(SignalConfig{ID: must(ParseSignalID(fmt.Sprintf("fork-%d", index))), Payload: must(EncodePayload(index))}))
		message := SignalAdmitted{Process: log.Root, Signal: signal, At: started.At}
		if _, err := branch.fold(Entry{LSN: branch.head + 1, Epoch: branch.epoch, Record: message}); err != nil {
			t.Fatal(err)
		}
	}
	if capture.Inbox.Len() != 3 || left.rootProcess.inbox().At(3).(Signal).ID() == right.rootProcess.inbox().At(3).(Signal).ID() {
		t.Fatal("a recovery writer changed another branch")
	}
}

func TestIdleProcessReleasesConsumedPayload(t *testing.T) {
	for _, boundary := range []string{"wait", "pause", "checkpoint"} {
		t.Run(boundary, func(t *testing.T) {
			process, payload := partiallyConsumedProcess(t, boundary)
			runtime.GC()
			runtime.GC()
			if payload.Value() != nil || process.inbox().Len() != 2 {
				t.Fatal("queue retained a consumed payload or lost pending messages")
			}
			runtime.KeepAlive(process)
		})
	}
}

func partiallyConsumedProcess(t *testing.T, boundary string) (*processState, weak.Pointer[byte]) {
	t.Helper()
	tree := must(integrityInitialLog(t).fold(nil))
	process := tree.rootProcess
	started := process.started
	process.execution = &boundaryExecution{}
	large := must(EncodePayload(strings.Repeat("x", 64<<10)))
	for index, payload := range []Payload{large, started.Input, started.Input} {
		signal := must(NewSignal(SignalConfig{ID: must(ParseSignalID(fmt.Sprintf("signal-%d", index))), Payload: payload}))
		message := SignalAdmitted{Process: started.Process, Signal: signal, At: started.At}
		if _, err := tree.fold(Entry{LSN: tree.head + 1, Epoch: tree.epoch, Record: message}); err != nil {
			t.Fatal(err)
		}
	}
	transition := must(Continue(1))
	if boundary == "wait" {
		transition = must(Yield(1, nil, kernelWait()))
	}
	step := Stepped{Process: started.Process, Step: 1, Delivered: 3, Transition: transition, At: started.At}
	if _, err := tree.fold(Entry{LSN: tree.head + 1, Epoch: tree.epoch, Record: step}); err != nil {
		t.Fatal(err)
	}
	switch boundary {
	case "pause":
		if _, err := tree.fold(Entry{LSN: tree.head + 1, Epoch: tree.epoch, Record: ControlRequested{Kind: ControlKindPause, Process: started.Process, Reason: "pause", At: started.At}}); err != nil {
			t.Fatal(err)
		}
	case "checkpoint":
		if _, err := process.checkpoint(); err != nil {
			t.Fatal(err)
		}
	}
	return process, weak.Make(&large.data[0])
}

func TestEmptyDeliveryReleasesUnconsumedPayloads(t *testing.T) {
	window, payload := emptyVisitorWindow(t)
	runtime.GC()
	runtime.GC()
	if window.Len() != 0 || payload.Value() != nil {
		t.Fatal("a step consuming nothing retained the inbox")
	}
	runtime.KeepAlive(window)
}

func emptyVisitorWindow(t *testing.T) (Inbox, weak.Pointer[byte]) {
	t.Helper()
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	large := must(EncodePayload(strings.Repeat("x", 64<<10)))
	signal := must(NewSignal(SignalConfig{ID: must(ParseSignalID("deferred")), Payload: large}))
	log = integrityAppend(log,
		SignalAdmitted{Process: log.Root, Signal: signal, At: started.At},
		Stepped{Process: log.Root, Step: 1, Transition: must(Complete(0, started.Input)), At: started.At})
	var window Inbox
	_, err := log.Walk(func(_ Entry, consumed Inbox) error {
		window = consumed
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return window, weak.Make(&large.data[0])
}
