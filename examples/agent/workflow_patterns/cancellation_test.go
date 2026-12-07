package main

import (
	"testing"

	"github.com/Tangerg/scope/examples/agent/internal/exampletest"
)

func TestCanceledExampleJoinsEveryOwnedChildBeforeClosing(t *testing.T) {
	exampletest.CheckChildCancellation(t, newWorkflowPatterns, patternRequest{Text: "cancel child work", Urgent: true})
}
