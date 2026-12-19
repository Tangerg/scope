package interaction

import (
	"fmt"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func BenchmarkCallBatchAdmission(b *testing.B) {
	for _, size := range []int{4, 64, 256} {
		b.Run(fmt.Sprintf("calls_%d", size), func(b *testing.B) {
			tools := concurrentToolSetTest(b, size, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
			current := mustValue(newDefinition(Config{Name: "test.batch", Description: "Admit a pending batch.", Tools: tools}))
			batch := callBatch{window: make([]chat.ToolCall, size), Invocations: make([]callInvocation, size)}
			turn := testTurn(3)
			for index := range batch.Invocations {
				id := turn.EffectID(uint32(index))
				batch.window[index] = requested("echo", fmt.Sprint(index))
				batch.Invocations[index] = callInvocation{Reference: id, Pending: &id}
			}
			b.ReportAllocs()
			for b.Loop() {
				if err := batch.validate(b.Context(), current, 1); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
