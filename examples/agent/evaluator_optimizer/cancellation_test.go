package main

import (
	"testing"

	agentrun "github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/examples/agent/internal/exampletest"
)

func TestCanceledExampleJoinsEveryOwnedChildBeforeClosing(t *testing.T) {
	build := func(compiler *agentrun.Compiler) (agentrun.Program[agentrun.Payload, agentrun.Payload], error) {
		return newEvaluatorOptimizer(compiler, []float64{0.5, 0.95}, 0.9)
	}
	exampletest.CheckChildCancellation(t, build, optimizationRequest{Objective: "cancel child work"})
}
