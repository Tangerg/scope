package child

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

var (
	parent    = value(run.ParseProcessID("root"))
	workerKey = value(run.ParseChildKey("worker"))
	worker    = value(parent.Child(workerKey))
	refusal   = value(run.NewFailure(run.FailureKindExternal, "test.refused", "refused"))
	finished  = decoded(`{"output":"done"}`)
)

func value[T any](result T, err error) T {
	if err != nil {
		panic(err)
	}
	return result
}

func decoded(termination string) (result run.Termination) {
	if err := jsonv2.Unmarshal([]byte(termination), &result); err != nil {
		panic(err)
	}
	return result
}

func TestInvocationAwaitsExactlyOneAnswerFromItsChild(t *testing.T) {
	for _, sample := range []struct {
		name   string
		answer run.Message
		want   Invocation
	}{
		{"exit", run.Exit{Child: worker, Termination: finished}, Exited(finished)},
		{"rejection", run.Rejection{Child: worker, Failure: refusal}, Rejected(refusal)},
	} {
		t.Run(sample.name, func(t *testing.T) {
			invocation := Open(worker)
			checkpoint := invocation
			for _, unrelated := range []run.Message{
				run.Signal{},
				run.Completion{Effect: run.EffectID{Process: parent, Step: 1}},
				run.Exit{Child: value(run.ParseProcessID("root/sibling")), Termination: finished},
				run.Rejection{Child: value(run.ParseProcessID("other/worker")), Failure: refusal},
			} {
				if invocation.Accept(unrelated) || invocation != checkpoint {
					t.Fatalf("%T answered another child", unrelated)
				}
			}
			if !invocation.Accept(sample.answer) || !invocation.Done() || invocation.Process().Valid() ||
				!reflect.DeepEqual(invocation, sample.want) {
				t.Fatalf("answer was not retained: %+v", invocation)
			}
			if invocation.Accept(sample.answer) {
				t.Fatal("a finished invocation accepted its answer again")
			}
			if checkpoint.Done() || checkpoint.Process() != worker {
				t.Fatal("advancing the child modified a prior copy")
			}
		})
	}
}

func TestAdvanceConsumesOnlyTheAnswerOfALoneChild(t *testing.T) {
	violation := errors.New("violation")
	exit := run.Exit{Child: worker, Termination: finished}
	later := run.Exit{Child: value(run.ParseProcessID("root/sibling")), Termination: finished}
	for _, sample := range []struct {
		name     string
		messages []run.Message
		consumed uint32
		done     bool
		err      error
	}{
		{"nothing yet", nil, 0, false, nil},
		{"answer before later work", []run.Message{exit, later}, 1, true, nil},
		{"another message first", []run.Message{later, exit}, 0, false, violation},
	} {
		t.Run(sample.name, func(t *testing.T) {
			invocation := Open(worker)
			consumed, err := invocation.Advance(value(run.NewInbox(sample.messages...)), violation)
			if consumed != sample.consumed || invocation.Done() != sample.done || !errors.Is(err, sample.err) {
				t.Fatalf("Advance = %d, %v; done=%t", consumed, err, invocation.Done())
			}
		})
	}
}

func TestSnapshotNeedsOnlyTheStrategyKeyToNameAnOpenChild(t *testing.T) {
	wire := value(jsonv2.Marshal(Open(worker)))
	var restored Invocation
	if err := jsonv2.Unmarshal(wire, &restored); err != nil || string(wire) != `"open"` {
		t.Fatalf("snapshot repeats what the kernel owns: %s, %v", wire, err)
	}
	point := runtest.RestorePoint(run.Payload{}, run.ExecutionState{}, parent)
	if err := restored.Restore(point, workerKey); err != nil || restored != Open(worker) {
		t.Fatalf("restored = %+v, %v", restored, err)
	}
	restored = Invocation{current: openChild{}}
	outstanding := runtest.RestorePoint(run.Payload{}, run.ExecutionState{}, parent, run.EffectPosition{Step: 1})
	if err := restored.Restore(outstanding, workerKey); err == nil {
		t.Fatal("a lone child was restored beside another outstanding Effect")
	}
	for _, answered := range []Invocation{{}, Exited(finished), Rejected(refusal)} {
		if err := answered.Restore(point, workerKey); err == nil {
			t.Fatal("an answered child was restored as the awaited one")
		}
	}
}

func TestInvocationDecodingIsStrictAndAtomic(t *testing.T) {
	for _, answered := range []Invocation{Exited(finished), Rejected(refusal)} {
		var restored Invocation
		if err := jsonv2.Unmarshal(value(jsonv2.Marshal(answered)), &restored); err != nil || !restored.Done() {
			t.Fatalf("answer did not round trip: %v", err)
		}
	}
	for _, raw := range []string{
		`null`, `{}`, `"starting"`, `{"process":"root/worker"}`,
		`{"termination":{"output":42},"extra":true}`,
		`{"termination":{"output":0},"rejection":{"kind":"external","code":"test.refused","message":"no"}}`,
	} {
		current := Open(worker)
		if err := jsonv2.Unmarshal([]byte(raw), &current); err == nil || current != Open(worker) {
			t.Fatalf("invalid obligation %s changed the open child: %v", raw, err)
		}
	}
	for _, invalid := range []Invocation{{}, Open(parent), Exited(run.Termination{}), Rejected(run.Failure{})} {
		if _, err := jsonv2.Marshal(invalid); err == nil || invalid.Valid() {
			t.Fatalf("invalid obligation was encoded: %+v", invalid)
		}
	}
	if _, _, err := Start(parent, run.ChildSpec{}); err == nil {
		t.Fatal("an unnamed child was started")
	}
}

func TestGroupRoutesEachAnswerOnceAcrossRestore(t *testing.T) {
	const count = 96
	key := func(position int) (run.ChildKey, error) { return run.ParseChildKey(fmt.Sprintf("task-%d", position)) }
	answers := make([]run.Message, count)
	group := make(Group, count)
	for position := range group {
		id := value(parent.Child(value(key(position))))
		group[position] = Open(id)
		answers[position] = run.Exit{Child: id, Termination: finished}
		if position%3 == 0 {
			answers[position] = run.Rejection{Child: id, Failure: refusal}
		}
	}
	accept := func(position, want int) {
		t.Helper()
		if got := group.Accept(answers[position]); got != want {
			t.Fatalf("answer %d reached %d, want %d", position, got, want)
		}
	}
	accept(count-1, count-1)
	accept(count-1, -1)
	if group.Done() || group.Accept(run.Signal{}) != -1 {
		t.Fatal("one answer ended the group")
	}

	snapshot := value(jsonv2.Marshal(group))
	group = nil
	if err := jsonv2.Unmarshal(snapshot, &group); err != nil {
		t.Fatal(err)
	}
	if err := group.Bind(t.Context(), parent, key); err != nil {
		t.Fatal(err)
	}
	accept(count-1, -1)
	for position := count - 2; position >= 0; position-- {
		accept(position, position)
	}
	if !group.Done() {
		t.Fatal("every answer arrived and the group is still open")
	}
	if err := make(Group, 1).Bind(t.Context(), parent, key); err == nil {
		t.Fatal("a child without an obligation was restored")
	}
}

func TestOutcomeClassifiesHowTheChildEnded(t *testing.T) {
	const code = "test.child"
	for _, sample := range []struct {
		name       string
		invocation Invocation
		output     string
		failure    string
	}{
		{"completed", Exited(finished), `"done"`, ""},
		{"rejected", Rejected(refusal), "", "test.refused"},
		{"failed", Exited(decoded(`{"failure":{"kind":"external","code":"test.broken","message":"broken"}}`)), "", "test.broken"},
		{"canceled", Exited(decoded(`{"cause":"host_cancellation","reason":"stop"}`)), "", code},
	} {
		t.Run(sample.name, func(t *testing.T) {
			output, failure, err := sample.invocation.Outcome(code, "worker")
			if err != nil || string(output.JSON()) != sample.output && sample.output != "" || (failure == nil) != (sample.failure == "") {
				t.Fatalf("Outcome = %s, %v, %v", output.JSON(), failure, err)
			}
			if failure != nil && string(failure.Code()) != sample.failure {
				t.Fatalf("failure code = %s", failure.Code())
			}
		})
	}
	if _, _, err := Open(worker).Outcome(code, "worker"); err == nil {
		t.Fatal("an open child already had an outcome")
	}
}
