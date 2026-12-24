package run

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"weak"

	"github.com/Tangerg/scope/jsonschema"
)

func inputSignal(id string, payload Payload) Signal {
	return must(NewSignal(SignalConfig{ID: must(ParseSignalID(id)), Payload: payload}))
}

func TestInboxKeepsAnswersApartFromQueuedSignals(t *testing.T) {
	first, second := inputSignal("first", must(EncodePayload(1))), inputSignal("second", must(EncodePayload(2)))
	answer := must(answerSignal(kernelWait().Key, must(EncodePayload(42))))
	source := []Message{first, answer, second}
	inbox := must(NewInbox(source...))
	slices.Reverse(source)
	clear(inbox.Messages())
	if answers := inbox.Messages(); len(answers) != 1 || !answers[0].(Signal).equal(answer) {
		t.Fatalf("answers = %+v", answers)
	}
	if queued := slices.Collect(inbox.Signals()); !slices.EqualFunc(queued, []Signal{first, second}, Signal.equal) {
		t.Fatalf("queued signals = %+v", queued)
	}
}

func TestStepConsumesTheSignalsItNames(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	queued := make([]Signal, 3)
	for index, id := range []string{"a", "b", "c"} {
		queued[index] = inputSignal(id, started.Input)
		log = integrityAppend(log, SignalAdmitted{Process: log.Root, Signal: queued[index], At: started.At})
	}
	a, b, c := queued[0], queued[1], queued[2]
	step := func(number uint64, seen int, consumed ...Signal) Stepped {
		return Stepped{Process: log.Root, Step: number, Signals: seen, Transition: consuming(must(Continue()), consumed...), At: started.At}
	}
	for name, refused := range map[string]Stepped{
		"never delivered":            step(1, 3, inputSignal("d", started.Input)),
		"admitted after the Step":    step(1, 2, c),
		"out of order":               step(1, 3, c, a),
		"named twice":                step(1, 3, a, a),
		"more than the queue offers": step(1, 4),
	} {
		if err := integrityAppend(log, refused).Validate(); !errors.Is(err, ErrInvalidTransition) {
			t.Errorf("%s: %v", name, err)
		}
	}
	log = integrityAppend(log, step(1, 3, b))
	captured := must(log.fold(nil)).rootProcess.materialize(must(NewExecutionState("fixture", 0)))
	kind, data, err := EncodeRecord(Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{captured}})
	if err != nil {
		t.Fatal(err)
	}
	cut := Log{Root: log.Root, Entries: []Entry{{LSN: log.Head() + 1, Epoch: log.Epoch(), Record: must(DecodeRecord(kind, data))}}}
	for _, base := range []Log{log, cut} {
		process := must(base.fold(nil)).rootProcess
		if !slices.EqualFunc(process.inbox.signals, []Signal{a, c}, Signal.equal) {
			t.Fatalf("complete=%t: queue = %+v", base.Complete(), process.inbox.signals)
		}
		if err := integrityAppend(base, SignalAdmitted{Process: base.Root, Signal: b, At: started.At}).Validate(); !errors.Is(err, ErrSignalConflict) {
			t.Fatalf("complete=%t: a consumed signal was admitted again: %v", base.Complete(), err)
		}
		drained := must(integrityAppend(base, step(2, 2, a, c)).fold(nil)).rootProcess
		if !drained.inbox.empty() || drained.usage().AcceptedMessages != 3 {
			t.Fatalf("complete=%t: drained queue = %+v", base.Complete(), drained.inbox)
		}
	}
}

func TestABatchIsAdmittedWholeOrNotAtAll(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), kernelTestTimeout)
	defer cancel()
	runtime := kernelRuntime(t, Config{})
	handle := must(runtime.Start(ctx, lifecycleEchoProgram(t, runtime, "test.batch"), StartRequest[int]{ID: hostStartID()}))
	waitForKernelStep(t, ctx, handle, 1)
	if err := handle.Pause(ctx, "hold the signals"); err != nil {
		t.Fatal(err)
	}
	first, second, third := inputSignal("first", must(EncodePayload(1))), inputSignal("second", must(EncodePayload(2))), inputSignal("third", must(EncodePayload(3)))
	changed := inputSignal("first", second.Payload())
	answer := func(id string) Signal {
		return must(NewSignal(SignalConfig{ID: must(ParseSignalID(id)), Wait: kernelWait().Key, Payload: must(EncodePayload(42))}))
	}
	for _, delivery := range []struct {
		name     string
		batch    []Signal
		admitted bool
		err      error
	}{
		{"a signal named twice", []Signal{first, second, first}, false, ErrSignalConflict},
		{"an ID with two payloads", []Signal{first, changed}, false, ErrSignalConflict},
		{"two answers to one Wait", []Signal{answer("one"), answer("another")}, false, ErrSignalConflict},
		{"two new signals", []Signal{first, second}, true, nil},
		{"the same signals again", []Signal{second, first}, false, nil},
		{"a changed signal among new ones", []Signal{third, changed}, false, ErrSignalConflict},
		{"a new signal among known ones", []Signal{first, third, second}, true, nil},
	} {
		if admitted, err := handle.DeliverSignals(ctx, delivery.batch...); admitted != delivery.admitted || !errors.Is(err, delivery.err) {
			t.Fatalf("%s: admitted=%t error=%v", delivery.name, admitted, err)
		}
	}
	var log []Signal
	for _, entry := range must(runtime.History(ctx, handle.ID())).Entries {
		if admission, ok := entry.Record.(SignalAdmitted); ok {
			log = append(log, admission.Signal)
		}
	}
	if !slices.EqualFunc(log, []Signal{first, second, third}, Signal.equal) {
		t.Fatalf("the log admitted %+v", log)
	}
}

func TestLiveDeliveryAndReplayKeepTheSameInbox(t *testing.T) {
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
			return Continue()
		}
		queued := slices.Collect(turn.Inbox.Signals())
		if len(queued) == 1 {
			return must(Complete(queued[0].Payload())).ConsumeSignals(queued[0].ID())
		}
		return must(Continue()).ConsumeSignals(queued[0].ID())
	}}
	program := must(rt.Build().Bind[int, int](BindingConfig{Definition: definition, Revision: "one"}))
	handle := must(rt.Start(ctx, program, StartRequest[int]{ID: hostStartID()}))
	receive := func() Inbox {
		t.Helper()
		select {
		case turn := <-offered:
			return turn.Inbox
		case <-ctx.Done():
			t.Fatal(ctx.Err())
			return Inbox{}
		}
	}
	deliver := func(start, end int) Inbox {
		t.Helper()
		seen := receive()
		var batch []Signal
		for i := start; i < end; i++ {
			batch = append(batch, inputSignal(fmt.Sprintf("signal-%d", i), must(EncodePayload(i))))
		}
		if accepted, err := handle.DeliverSignals(ctx, batch...); err != nil || !accepted {
			t.Fatalf("signal delivery: %t, %v", accepted, err)
		}
		return seen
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
		if !inbox.empty() {
			consumed = append(consumed, inbox)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := restoreTree(ctx, rt.config.ProgramResolver, program.Erase(), history); err != nil {
		t.Fatal(err)
	}
	if !first.empty() || !receive().empty() {
		t.Fatal("first step observed a later signal")
	}
	values := func(inbox Inbox) []int {
		var values []int
		for signal := range inbox.Signals() {
			values = append(values, must(signal.Payload().Decode[int]()))
		}
		return values
	}
	for _, seen := range []Inbox{second, receive()} {
		if !slices.Equal(values(seen), []int{1, 2, 3, 4, 5}) {
			t.Fatalf("second step received %v", values(seen))
		}
	}
	if len(consumed) != 8 {
		t.Fatalf("walk visited %d consumed signals", len(consumed))
	}
	for index, inbox := range consumed {
		if !slices.Equal(values(inbox), []int{index + 1}) {
			t.Fatalf("visit %d reported %v", index, values(inbox))
		}
	}
}

func TestCheckpointForksAppendIndependently(t *testing.T) {
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	tree := must(log.fold(nil))
	for _, id := range []string{"a", "b", "c"} {
		message := SignalAdmitted{Process: log.Root, Signal: inputSignal(id, started.Input), At: started.At}
		if _, err := tree.fold(Entry{LSN: tree.head + 1, Epoch: tree.epoch, Record: message}); err != nil {
			t.Fatal(err)
		}
	}
	capture := tree.rootProcess.materialize(ExecutionState{})
	cut := Log{Root: log.Root, Entries: []Entry{{LSN: tree.head + 1, Epoch: tree.epoch, Record: Checkpoint{StartedProcesses: 1, Processes: []ProcessCheckpoint{capture}}}}}
	left, right := must(cut.fold(nil)), must(cut.fold(nil))
	for index, branch := range []*treeState{left, right} {
		message := SignalAdmitted{Process: log.Root, Signal: inputSignal(fmt.Sprintf("fork-%d", index), must(EncodePayload(index))), At: started.At}
		if _, err := branch.fold(Entry{LSN: branch.head + 1, Epoch: branch.epoch, Record: message}); err != nil {
			t.Fatal(err)
		}
	}
	if len(capture.Inbox.signals) != 3 || left.rootProcess.inbox.signals[3].ID() == right.rootProcess.inbox.signals[3].ID() {
		t.Fatal("a recovery writer changed another branch")
	}
}

func TestIdleProcessReleasesConsumedPayload(t *testing.T) {
	next := kernelWait()
	next.Key = must(ParseWaitKey("next"))
	waits, continues := must(Yield(nil, next)), must(Continue())
	for name, consume := range map[string]func(*testing.T, Payload) *processState{
		"signal then wait": func(t *testing.T, large Payload) *processState { return consumedSignalProcess(t, large, waits) },
		"signal then pause": func(t *testing.T, large Payload) *processState {
			return paused(consumedSignalProcess(t, large, continues))
		},
		"answer then pause": func(t *testing.T, large Payload) *processState {
			return paused(consumedAnswerProcess(t, large, continues))
		},
	} {
		t.Run(name, func(t *testing.T) {
			process, payload := func() (*processState, weak.Pointer[byte]) {
				large := must(EncodePayload(strings.Repeat("x", 64<<10)))
				return consume(t, large), weak.Make(&large.data[0])
			}()
			runtime.GC()
			runtime.GC()
			if payload.Value() != nil || len(process.inbox.signals)+len(process.inbox.messages) != 2 {
				t.Fatal("queue retained a consumed payload or lost what is still queued")
			}
			runtime.KeepAlive(process)
		})
	}
}

func paused(process *processState) *processState {
	process.control(ControlRequested{Kind: ControlKindPause, Process: process.started.Process, Reason: "idle", At: process.started.At})
	return process
}

func consumedSignalProcess(t *testing.T, large Payload, next Transition) *processState {
	t.Helper()
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	first := inputSignal("first", large)
	for _, signal := range []Signal{first, inputSignal("second", started.Input), inputSignal("third", started.Input)} {
		log = integrityAppend(log, SignalAdmitted{Process: log.Root, Signal: signal, At: started.At})
	}
	step := Stepped{Process: log.Root, Step: 1, Signals: 3, Transition: consuming(next, first), At: started.At}
	return must(integrityAppend(log, step).fold(nil)).rootProcess
}

func consumedAnswerProcess(t *testing.T, large Payload, next Transition) *processState {
	t.Helper()
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	waits := make([]Wait, 3)
	for index := range waits {
		waits[index] = kernelWait()
		waits[index].Key = must(ParseWaitKey(fmt.Sprintf("wait-%d", index)))
		waits[index].AnswerSchema, waits[index].MaxAnswerBytes = must(jsonschema.For[string]()), len(large.data)
	}
	log = integrityAppend(log, Stepped{Process: log.Root, Step: 1, Transition: must(Yield(nil, waits...)), At: started.At})
	for index, payload := range []Payload{large, started.Input, started.Input} {
		answer := must(NewSignal(SignalConfig{ID: must(ParseSignalID(fmt.Sprintf("answer-%d", index))), Wait: waits[index].Key, Payload: payload}))
		log = integrityAppend(log, SignalAdmitted{Process: log.Root, Signal: answer, At: started.At})
	}
	step := Stepped{Process: log.Root, Step: 2, Messages: 1, Transition: next, At: started.At}
	return must(integrityAppend(log, step).fold(nil)).rootProcess
}

func TestVisitorOfAStepThatConsumedNothingRetainsNoPayload(t *testing.T) {
	seen, payload := emptyVisit(t)
	runtime.GC()
	runtime.GC()
	if !seen.empty() || payload.Value() != nil {
		t.Fatal("a step consuming nothing retained the inbox")
	}
	runtime.KeepAlive(seen)
}

func emptyVisit(t *testing.T) (Inbox, weak.Pointer[byte]) {
	t.Helper()
	log := integrityInitialLog(t)
	started := log.Entries[0].Record.(Started)
	large := must(EncodePayload(strings.Repeat("x", 64<<10)))
	log = integrityAppend(log,
		SignalAdmitted{Process: log.Root, Signal: inputSignal("deferred", large), At: started.At},
		Stepped{Process: log.Root, Step: 1, Transition: must(Complete(started.Input)), At: started.At})
	var seen Inbox
	_, err := log.Walk(func(_ Entry, consumed Inbox) error {
		seen = consumed
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return seen, weak.Make(&large.data[0])
}
