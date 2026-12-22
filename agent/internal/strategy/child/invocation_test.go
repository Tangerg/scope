package child

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func value[T any](result T, err error) T {
	if err != nil {
		panic(err)
	}
	return result
}

func TestInvocationRetainsOnlyOutstandingObligation(t *testing.T) {
	parent := value(run.ParseProcessID("root"))
	key := value(run.ParseChildKey("worker"))
	process := value(parent.Child(key))
	id := run.EffectID{Process: parent, Step: 3, Index: 1}
	invocation := single(id, key)
	checkpoint := invocation
	other := run.Completion{Effect: run.EffectID{Process: parent, Step: 3, Index: 0}, Outcome: value(run.NewSettlement(run.SettlementStatusSucceeded, value(run.EncodePayload(process))))}
	if matched, err := invocation.Accept(other); matched || err != nil {
		t.Fatalf("unrelated completion=%t %v", matched, err)
	}
	if matched, err := invocation.Confirm(other, key); matched || err != nil {
		t.Fatalf("batch routing bypassed the single request identity: %t %v", matched, err)
	}
	completion := other
	completion.Effect = id
	if matched, err := invocation.Accept(completion); !matched || err != nil {
		t.Fatal(matched, err)
	}
	if invocation.Starting() || invocation.Process() != process || invocation.Done() {
		t.Fatal("child start receipt retained duplicate lifecycle")
	}
	var termination run.Termination
	if err := jsonv2.Unmarshal([]byte(`{"output":"done"}`), &termination); err != nil {
		t.Fatal(err)
	}
	if matched, err := invocation.Accept(run.Exit{Child: process, Termination: termination}); !matched || err != nil {
		t.Fatal(matched, err)
	}
	if matched, err := checkpoint.Accept(completion); !matched || err != nil || checkpoint.Process() != process {
		t.Fatal("advancing the child modified a prior snapshot", err)
	}
	if invocation.Process().Valid() || !invocation.Done() || !invocation.Termination().Valid() {
		t.Fatal("exit retained active membership")
	}
}

func TestInvocationRejectsContradictoryStateAndForeignParent(t *testing.T) {
	parent := value(run.ParseProcessID("root"))
	id := run.EffectID{Process: parent, Step: 1}
	process := value(run.ParseProcessID("other/worker"))
	invocation := single(id, value(run.ParseChildKey("worker")))
	original := invocation
	for _, raw := range []string{
		`{}`, `{"request":"root/1/0","process":"other/worker"}`, `{"process":"root"}`,
		`{"termination":{"output":0},"rejection":{"kind":"external","code":"test.refused","message":"no"}}`,
		`"unrecognized"`,
	} {
		if err := jsonv2.Unmarshal([]byte(raw), &invocation); err == nil || invocation != original {
			t.Fatalf("invalid state changed the request: %s, %v", raw, err)
		}
	}
	completion := run.Completion{Effect: id, Outcome: value(run.NewSettlement(run.SettlementStatusSucceeded, value(run.EncodePayload(process))))}
	if matched, err := invocation.Accept(completion); matched || !errors.Is(err, ErrInvalidMessage) {
		t.Fatal("foreign child was accepted")
	}
	completion.Outcome = value(run.NewSettlement(run.SettlementStatusSucceeded, value(run.EncodePayload(value(run.ParseProcessID("root/sibling"))))))
	if matched, err := invocation.Accept(completion); matched || !errors.Is(err, ErrInvalidMessage) || invocation != original {
		t.Fatal("sibling was accepted or advanced the request", err)
	}
	if !invocation.Starting() || invocation.Process().Valid() {
		t.Fatal("rejected completion advanced state")
	}
}

func TestChildProtocolRejectsMalformedOrOutOfPhaseMessages(t *testing.T) {
	parent := value(run.ParseProcessID("root"))
	process := value(run.ParseProcessID("root/child"))
	id := run.EffectID{Process: parent, Step: 1}
	failure := value(run.NewFailure(run.FailureKindExternal, "test.refused", "refused"))
	for _, invalid := range []Invocation{{}, Exited(run.Termination{}), Rejected(run.Failure{}), Running(run.ProcessID{}), single(run.EffectID{}, run.ChildKey{})} {
		if invalid.Valid() {
			t.Fatal("invalid obligation accepted")
		}
	}
	for _, message := range []run.Message{
		run.Completion{Effect: id},
		run.Completion{Effect: id, Outcome: value(run.NewSettlement(run.SettlementStatusSucceeded, value(run.ParsePayload([]byte(`3`)))))},
		run.Completion{Effect: id, Outcome: value(run.NewSettlement(run.SettlementStatusUnknown, value(run.ParsePayload([]byte(`null`)))))},
	} {
		invocation := single(id, value(run.ParseChildKey("worker")))
		if accepted, err := invocation.Accept(message); accepted || err == nil {
			t.Fatal("invalid completion accepted", message)
		}
	}
	invocation := single(id, value(run.ParseChildKey("worker")))
	if accepted, err := invocation.Accept(run.Completion{Effect: id, Outcome: value(run.NewFailedSettlement(failure, run.Payload{}))}); !accepted || err != nil || invocation.Starting() || !invocation.Rejection().Valid() {
		t.Fatal("admission failure was not transferred", err)
	}
	invocation = Running(process)
	if accepted, err := invocation.Accept(run.Signal{}); accepted || err != nil {
		t.Fatal("external input consumed as child message")
	}
	if accepted, err := invocation.Accept(run.Exit{Child: parent}); accepted || err != nil {
		t.Fatal("unrelated exit consumed")
	}
	if _, _, err := Start(run.EffectID{}, run.ChildSpec{}); err == nil {
		t.Fatal("invalid start accepted")
	}
}

// A strategy may add context around a child protocol violation, but the
// Failure the Runtime records stays the one this package declares.
func TestInvalidMessageCarriesOneContractClassification(t *testing.T) {
	id := run.EffectID{Process: value(run.ParseProcessID("root")), Step: 1}
	invocation := single(id, value(run.ParseChildKey("worker")))
	_, err := invocation.Accept(run.Completion{Effect: id, Outcome: value(run.NewSettlement(run.SettlementStatusSucceeded, value(run.ParsePayload([]byte(`{"not":"a child start result"}`)))))})
	failure, classified := run.StepFailure(fmt.Errorf("strategy context: %w", err))
	if !classified || failure.Kind() != run.FailureKindContract || failure.Code() != "strategy.child.message_invalid" {
		t.Fatalf("StepFailure = %+v, %t", failure, classified)
	}
}

func TestBatchRestoresOnlyOneDeclaredWindow(t *testing.T) {
	parent := value(run.ParseProcessID("parent"))
	keys := []run.ChildKey{value(run.ParseChildKey("first")), value(run.ParseChildKey("second"))}
	expected := func(index int) (run.ChildKey, error) { return keys[index], nil }
	first, second := run.EffectPosition{Step: 2}, run.EffectPosition{Step: 2, Index: 1}
	for _, sample := range []struct {
		name      string
		wire      string
		positions []run.EffectPosition
		valid     bool
	}{
		{"one start", `["starting","running"]`, []run.EffectPosition{first}, true},
		{"queued out of order", `["starting","starting"]`, []run.EffectPosition{second, first}, true},
		{"missing", `["starting","starting"]`, []run.EffectPosition{first}, false},
		{"wrong slot", `["starting","running"]`, []run.EffectPosition{second}, false},
		{"step", `["starting","starting"]`, []run.EffectPosition{first, {Step: 3, Index: 1}}, false},
		{"extra", `["running","running"]`, []run.EffectPosition{first}, false},
		{"outside window", `["starting","running"]`, []run.EffectPosition{{Step: 2, Index: 2}}, false},
	} {
		t.Run(sample.name, func(t *testing.T) {
			var items []Invocation
			if err := jsonv2.Unmarshal([]byte(sample.wire), &items); err != nil {
				t.Fatal(err)
			}
			batch := new(Cursor).Batch(len(items), func(index int) *Invocation { return &items[index] }, expected)
			point := runtest.RestorePoint(run.Payload{}, run.ExecutionState{}, parent, sample.positions...)
			step, err := batch.Restore(t.Context(), point)
			if !sample.valid {
				if err == nil {
					t.Fatal("accepted inconsistent window")
				}
				return
			}
			if err != nil || step != 2 || !items[0].Starting() {
				t.Fatal("lost the original start", err)
			}
			if len(sample.positions) == 1 && items[1].Process() != value(parent.Child(keys[1])) {
				t.Fatal("wrong child")
			}
		})
	}
}

func TestBatchRoutesOnlyTheExactRequestAndRunningChild(t *testing.T) {
	parent := value(run.ParseProcessID("parent"))
	process := value(run.ParseProcessID("parent/second"))
	launch := run.Turn{Process: parent, Step: 2}
	second := run.EffectID{Process: parent, Step: 2, Index: 1}
	items := []Invocation{Pending(), Pending()}
	cursor := NewCursor(launch)
	batch := cursor.Batch(len(items), func(i int) *Invocation { return &items[i] }, func(index int) (run.ChildKey, error) { return run.ParseChildKey([]string{"first", "second"}[index]) })
	success := value(run.NewSettlement(run.SettlementStatusSucceeded, value(run.EncodePayload(process))))
	for _, wrong := range []run.EffectID{
		{Process: parent, Step: 2, Index: ^uint32(0)},
		{Process: parent, Step: 1, Index: 1},
		{Process: value(run.ParseProcessID("another")), Step: 2, Index: 1},
	} {
		if index, err := batch.Accept(run.Completion{Effect: wrong, Outcome: success}); err != nil || index >= 0 {
			t.Fatalf("unrelated receipt matched slot %d: %v", index, err)
		}
	}
	if index, err := batch.Accept(run.Completion{Effect: second}); !errors.Is(err, ErrInvalidMessage) || index >= 0 {
		t.Fatalf("malformed receipt matched slot %d: %v", index, err)
	}
	receipt := run.Completion{Effect: second, Outcome: success}
	var termination run.Termination
	if err := jsonv2.Unmarshal([]byte(`{"output":1}`), &termination); err != nil {
		t.Fatal(err)
	}
	exit := run.Exit{Child: process, Termination: termination}
	for _, step := range []struct {
		message run.Message
		want    int
	}{{exit, -1}, {receipt, 1}, {receipt, -1}, {exit, 1}, {exit, -1}} {
		if got, err := batch.Accept(step.message); err != nil || got != step.want {
			t.Fatalf("%T matched slot %d, want %d: %v", step.message, got, step.want, err)
		}
	}
	if !items[0].Starting() || !items[1].Done() {
		t.Fatal("receipts advanced the wrong child")
	}
}

func TestInvocationProtectsItsObligationDuringEncoding(t *testing.T) {
	id := run.EffectID{Process: value(run.ParseProcessID("parent")), Step: 1}
	pending := single(id, value(run.ParseChildKey("worker")))
	snapshot := pending
	change := jsonv2.MarshalFunc(func(request *singleStart) ([]byte, error) {
		request.id.Step++
		return []byte("null"), nil
	})
	wire := value(jsonv2.Marshal(pending, jsonv2.WithMarshalers(change), jsonv2.OmitZeroStructFields(true)))
	var restored Invocation
	if err := jsonv2.Unmarshal(wire, &restored); err != nil || string(wire) != `"starting"` {
		t.Fatal("record stored a duplicate start identity", string(wire), err)
	}
	point := runtest.RestorePoint(run.Payload{}, run.ExecutionState{}, id.Process, id.Position())
	key := value(run.ParseChildKey("worker"))
	if err := restored.RestoreSingle(point, key); err != nil {
		t.Fatal(err)
	}
	process := value(id.Process.Child(key))
	completion := run.Completion{Effect: id, Outcome: value(run.NewSettlement(run.SettlementStatusSucceeded, value(run.EncodePayload(process))))}
	for _, current := range []Invocation{pending, snapshot, restored} {
		if ok, err := current.Accept(completion); !ok || err != nil || current.Process() != process {
			t.Fatalf("encoding changed the pending request: %v", err)
		}
	}
	for _, invalid := range []Invocation{{}, Running(id.Process)} {
		if _, err := jsonv2.Marshal(invalid); err == nil {
			t.Fatal("encoded a missing obligation or a root as a running child")
		}
	}
}

func TestBatchRoutesLateStartsAndOutOfOrderExitsAcrossRestore(t *testing.T) {
	const count = 96
	var termination run.Termination
	if err := jsonv2.Unmarshal([]byte(`{"output":1}`), &termination); err != nil {
		t.Fatal(err)
	}
	parent := value(run.ParseProcessID("workers"))
	slots := make([]Invocation, count)
	processes := make([]run.ProcessID, count)
	receipts := make([]run.Completion, count)
	for i := range slots {
		id := run.EffectID{Process: parent, Step: 1, Index: uint32(i)}
		processes[i] = value(parent.Child(value(run.ParseChildKey(fmt.Sprintf("task-%d", i)))))
		slots[i] = Pending()
		receipts[i] = run.Completion{Effect: id, Outcome: value(run.NewSettlement(run.SettlementStatusSucceeded, value(run.EncodePayload(processes[i]))))}
	}
	view := func() Batch {
		cursor := NewCursor(run.Turn{Process: parent, Step: 1})
		return cursor.Batch(len(slots), func(i int) *Invocation { return &slots[i] }, func(index int) (run.ChildKey, error) { key, _ := processes[index].Key(); return key, nil })
	}
	batch := view()
	accept := func(msg run.Message, want int) {
		t.Helper()
		if got, err := batch.Accept(msg); err != nil || got != want {
			t.Fatalf("accepted %T at %d, want %d: %v", msg, got, want, err)
		}
	}
	exit := func(i int) run.Exit { return run.Exit{Child: processes[i], Termination: termination} }
	for i := 1; i < count; i++ {
		accept(receipts[i], i)
	}
	accept(exit(count-1), count-1)
	accept(exit(count-1), -1)
	accept(exit(0), -1)
	if batch.Admitted() || batch.Drained() {
		t.Fatal("an early exit settled the first start")
	}
	accept(receipts[0], 0)
	accept(exit(0), 0)
	if !batch.Admitted() || batch.Drained() {
		t.Fatal("a late start changed other children")
	}
	foreign := exit(1)
	foreign.Child = value(run.ParseProcessID("other/task-1"))
	accept(foreign, -1)
	snapshot := value(jsonv2.Marshal(slots))
	slots = nil
	if err := jsonv2.Unmarshal(snapshot, &slots); err != nil {
		t.Fatal(err)
	}
	batch = view()
	if err := batch.RestoreAdmitted(t.Context(), parent); err != nil {
		t.Fatal(err)
	}
	accept(exit(0), -1)
	for i := count - 2; i > 0; i-- {
		accept(exit(i), i)
	}
	if !batch.Drained() {
		t.Fatal("the final exit left outstanding children")
	}
	accept(exit(1), -1)
}

func TestInvocationStrictNestedDecodingIsAtomic(t *testing.T) {
	request := run.EffectID{Process: value(run.ParseProcessID("parent")), Step: 1}
	for _, raw := range []string{
		`{"process":"parent/worker","extra":true}`,
		`{"process":"parent/worker","process":"parent/next"}`,
		`{"process":"parent/worker","termination":{"output":42}}`,
		`{"request":"parent/0/2"}`,
		`null`,
	} {
		current := single(request, value(run.ParseChildKey("worker")))
		original := current
		if err := jsonv2.Unmarshal([]byte(raw), &current); err == nil || current != original {
			t.Fatalf("invalid obligation %s changed the pending request: %v", raw, err)
		}
	}
}
