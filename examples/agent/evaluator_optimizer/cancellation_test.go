package main

import (
	"testing"

	agentrun "github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/examples/agent/internal/exampletest"
)

func TestCanceledExampleJoinsEveryOwnedChildBeforeClosing(t *testing.T) {
	newProgram := func(build agentrun.Build) (agentrun.Program[agentrun.Payload, agentrun.Payload], error) {
		return newEvaluatorOptimizer(build, []float64{0.5, 0.95}, 0.9)
	}
	exampletest.CheckChildCancellation(t, newProgram, optimizationRequest{Objective: "cancel child work"})
}
