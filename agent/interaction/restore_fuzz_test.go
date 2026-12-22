package interaction

import (
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/tool"
)

func FuzzInteractionRestoreRoundTrip(f *testing.F) {
	tools := concurrentToolSetTest(f, 2, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
	definition := mustValue(newDefinition(Config{Name: "test.restore", Description: "Restore recorded interaction progress.", Tools: tools, MaxModelCalls: run.NewQuota(4), ContextPreparer: unusedPreparer}))
	reference := testTurn(3).EffectID(0)
	first := testTurn(1).EffectID(0).Position()
	states := []run.RestorePoint{
		recordPoint(recordedProgress(executionProgress{Preparation: &contextPreparation{}}), first),
		recordPoint(recordedProgress(executionProgress{ModelCallCount: 1}), first),
		recordPoint(recordedProgress(executionProgress{ModelCallCount: 1, ToolRound: &toolCallRound{
			Response: callResponse(requested("echo", "call")),
			Batch:    callBatch{Invocations: []callInvocation{{reference: reference.Position()}}},
		}}), reference.Position()),
	}
	for index, state := range states {
		if _, err := definition.Restore(f.Context(), state); err != nil {
			f.Fatalf("seed %d is not a restorable state: %v", index, err)
		}
	}
	conformancetest.FuzzRestoreRoundTrip(f, definition, executionStateKind, states...)
}
