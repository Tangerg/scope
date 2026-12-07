package main

import (
	"testing"

	"github.com/Tangerg/scope/examples/agent/internal/exampletest"
)

func TestCanceledExampleJoinsEveryOwnedChildBeforeClosing(t *testing.T) {
	exampletest.CheckChildCancellation(t, newOrchestratorWorkers, orchestrationGoal{Objective: "cancel child work"})
}
