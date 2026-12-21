package interaction

import (
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/core/tool"
)

func FuzzInteractionRestoreRoundTrip(f *testing.F) {
	tools := concurrentToolSetTest(f, 2, scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }})
	definition := mustValue(newDefinition(Config{Name: "test.restore", Description: "Restore recorded interaction progress.", Tools: tools, MaxModelCalls: run.NewQuota(4), ContextPreparer: unusedPreparer}))
	reference := testTurn(3).EffectID(0)
	seeds := []executionState{
		{WorkingContext: workingContext{Input: testInput()}},
		{WorkingContext: workingContext{Input: testInput()}, Preparation: &contextPreparation{}},
		{WorkingContext: workingContext{Input: testInput()}, ModelCallCount: 1},
		{WorkingContext: workingContext{Input: testInput()}, ModelCallCount: 1, ToolRound: &toolCallRound{
			Response: callResponse(requested("echo", "call")),
			Batch:    &callBatch{Invocations: []callInvocation{{reference: reference.Position()}}},
		}},
	}
	states := make([]run.RestorePoint, len(seeds))
	for index, seed := range seeds {
		switch index {
		case 1, 2:
			states[index] = runtest.RestorePoint(run.ExecutionState{}, testTurn(1).Process, testTurn(1).EffectID(0).Position())
		case 3:
			states[index] = runtest.RestorePoint(run.ExecutionState{}, testTurn(1).Process, reference.Position())
		}
		states[index].State = mustValue(seed.snapshot())
		if _, err := definition.Restore(f.Context(), states[index]); err != nil {
			f.Fatalf("seed %d is not a restorable state: %v", index, err)
		}
	}
	conformancetest.FuzzRestoreRoundTrip(f, definition, executionStateKind, states...)
}
