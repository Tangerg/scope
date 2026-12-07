package main

import (
	"testing"

	"github.com/Tangerg/scope/examples/agent/internal/exampletest"
)

func TestCanceledExampleJoinsPendingChildAdmissionBeforeClosing(t *testing.T) {
	exampletest.CheckChildCancellation(t, newManagedWorkflow, request{Text: "cancel child work"})
}
