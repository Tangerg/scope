package main

import (
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/examples/agent/internal/exampletest"
)

func TestCanceledExampleJoinsEveryOwnedChildBeforeClosing(t *testing.T) {
	newProgram := func(build run.Build) (run.Program[run.Payload, run.Payload], error) {
		return newEvaluatorOptimizer(build, []float64{0.5, 0.95}, 0.9)
	}
	exampletest.CheckChildCancellation(t, newProgram, optimizationRequest{Objective: "cancel child work"})
}
