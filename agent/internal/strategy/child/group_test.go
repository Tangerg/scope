package child

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"reflect"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

func TestGroupRoutesEachAnswerOnceAcrossRestore(t *testing.T) {
	const count = 96
	digest := run.ComputeDigest([]byte("worker"))
	var program run.ProgramRef
	if err := jsonv2.Unmarshal(fmt.Appendf(nil, `{"name":"test.worker","build":"test","contract":%[1]q,"configuration":%[1]q,"revision":"","children":%[1]q,"dispatch":false}`, digest), &program); err != nil {
		t.Fatal(err)
	}
	key := func(position int) (run.ChildKey, error) { return run.ParseChildKey(fmt.Sprintf("task-%d", position)) }
	answers := make([]run.Message, count)
	var group Group
	for position := range count {
		spec := run.ChildSpec{Key: value(key(position)), Program: program, Input: value(run.EncodePayload(position))}
		value(group.Start(parent, spec))
		id := value(parent.Child(spec.Key))
		answers[position] = run.Exit{Child: id, Termination: finished}
		if position%3 == 0 {
			answers[position] = run.StartRejection{Child: id, Failure: refusal}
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
	if group.Open() != count-1 || group.Accept(run.Signal{}) != -1 {
		t.Fatal("one answer did not close exactly its child")
	}

	snapshot := value(jsonv2.Marshal(group))
	if err := jsonv2.Unmarshal(snapshot, &group); err != nil {
		t.Fatal(err)
	}
	if err := group.Bind(t.Context(), parent, key); err != nil {
		t.Fatal(err)
	}
	if group.Len() != count || group.Open() != count-1 {
		t.Fatalf("restored %d children, %d open", group.Len(), group.Open())
	}
	accept(count-1, -1)
	for position := count - 2; position >= 0; position-- {
		accept(position, position)
	}
	if group.Open() != 0 {
		t.Fatal("every answer arrived and the group is still open")
	}
	for position, member := range group.All() {
		if _, want := answer(answers[position]); !reflect.DeepEqual(member, want) {
			t.Fatalf("child %d does not hold its own answer", position)
		}
	}
	absent := NewGroup(Invocation{})
	if err := absent.Bind(t.Context(), parent, key); err == nil {
		t.Fatal("a child without an obligation was restored")
	}
}

func BenchmarkGroupSnapshot(b *testing.B) {
	group := NewGroup(slices.Repeat([]Invocation{Open(run.ProcessID{})}, 128)...)
	wire := value(jsonv2.Marshal(group))
	b.Run("encode", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := jsonv2.Marshal(group); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("decode", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var restored Group
			if err := jsonv2.Unmarshal(wire, &restored); err != nil {
				b.Fatal(err)
			}
		}
	})
}
