package child

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

func BenchmarkChildSnapshot(b *testing.B) {
	parent := value(run.ParseProcessID("root"))
	batch := make([]Invocation, 128)
	for index := range batch {
		key := value(run.ParseChildKey(fmt.Sprintf("worker-%d", index)))
		batch[index] = Running(value(parent.Child(key)))
	}
	wire := value(jsonv2.Marshal(batch))
	b.Run("encode", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			if _, err := jsonv2.Marshal(batch); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("decode", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			var restored []Invocation
			if err := jsonv2.Unmarshal(wire, &restored); err != nil {
				b.Fatal(err)
			}
		}
	})
}
