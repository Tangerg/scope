package child

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

func TestGroupRoutesEachAnswerOnceAcrossRestore(t *testing.T) {
	const count = 96
	digest := run.ComputeDigest([]byte("worker"))
	var program run.ProgramRef
	if err := jsonv2.Unmarshal(fmt.Appendf(nil, `{"name":"test.worker","build":"test","contract":%[1]q,"configuration":%[1]q,"revision":"","children":%[1]q,"dispatch":false,"graceful":false}`, digest), &program); err != nil {
		t.Fatal(err)
	}
	key := func(position int) (run.ChildKey, error) { return run.ParseChildKey(fmt.Sprintf("task-%d", position)) }
	answers := make([]run.Message, count)
	var group Group
	for position := range count {
		spec := run.ChildSpec{Key: must(key(position)), Program: program, Input: must(run.EncodePayload(position))}
		must(group.Start(parent, spec))
		id := must(parent.Child(spec.Key))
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

	snapshot := must(jsonv2.Marshal(group))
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

func BenchmarkGroupAnswers(b *testing.B) {
	key := func(position int) (run.ChildKey, error) { return run.ParseChildKey(fmt.Sprintf("task-%d", position)) }
	for _, count := range []int{4, 64, 512} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			wire := must(jsonv2.Marshal(NewGroup(slices.Repeat([]Invocation{Unbound()}, count)...)))
			exits := make([]run.Message, count)
			for position := range exits {
				exits[position] = run.Exit{Child: must(parent.Child(must(key(position)))), Termination: finished}
			}
			slices.Reverse(exits)
			b.ReportAllocs()
			for b.Loop() {
				var restored Group
				if err := jsonv2.Unmarshal(wire, &restored); err != nil {
					b.Fatal(err)
				}
				if err := restored.Bind(b.Context(), parent, key); err != nil {
					b.Fatal(err)
				}
				for _, exit := range exits {
					restored.Accept(exit)
				}
				if restored.Open() != 0 {
					b.Fatal("an answer reached no child")
				}
			}
		})
	}
}

func BenchmarkGroupSnapshot(b *testing.B) {
	group := NewGroup(slices.Repeat([]Invocation{Unbound()}, 128)...)
	wire := must(jsonv2.Marshal(group))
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
