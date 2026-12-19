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
			calls := make([]chat.ToolCall, size)
			batch := callBatch{Invocations: make([]callInvocation, size)}
			turn := testTurn(3)
			for index := range batch.Invocations {
				id := turn.EffectID(uint32(index))
				calls[index] = requested("echo", fmt.Sprint(index))
				batch.Invocations[index] = callInvocation{Reference: id, Pending: &id}
			}
			batch.window = admittedCalls(b, current.tools, calls...)
			b.ReportAllocs()
			for b.Loop() {
				if err := batch.validate(b.Context(), current); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
