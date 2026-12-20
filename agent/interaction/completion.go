package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// Artifact is one successful, schema-validated Delegate output, identified by
// its exact Delegate binding rather than a Go type.
type Artifact struct{ record artifactRecord }

// ModelCallSequence and ToolCallID together identify the output across recovery.
func (a Artifact) ModelCallSequence() uint64 { return a.record.ModelCallSequence }

func (a Artifact) ToolCallID() string { return a.record.ToolCallID }

func (a Artifact) DelegateName() string { return a.record.DelegateName }

// Output has already satisfied the exact Delegate's output schema.
func (a Artifact) Output() run.Payload { return a.record.Output }

// CompletionCandidate is the immutable model context and semantic output
// proposed by an Interaction together with all successful Delegate Artifacts
// available at that boundary.
// The execution only appends to admitted messages and artifacts. A candidate
// can keep those prefixes across retries and detach only what a validator reads.
type CompletionCandidate struct {
	workingContext *chat.Request
	output         Output
	artifacts      []artifactRecord
}

// WorkingContext returns an independently owned copy of the model context
// preceding this candidate. It is Interaction state, not Host conversation or
// transcript history, and it does not yet contain the candidate Output.
func (c CompletionCandidate) WorkingContext() *chat.Request {
	return c.workingContext.Clone()
}

// Output returns an independently owned candidate Output.
func (c CompletionCandidate) Output() Output { return c.output.clone() }

// Artifacts returns an independently owned slice of successful Delegate outputs
// in original model ToolCall order across model calls. Each Artifact is immutable.
func (c CompletionCandidate) Artifacts() []Artifact {
	values := make([]Artifact, len(c.artifacts))
	for index, record := range c.artifacts {
		values[index] = Artifact{record: record}
	}
	return values
}

// CompletionDecision is the explicit result of a CompletionValidator. Its zero
// value is invalid.
type CompletionDecision struct {
	accepted bool
	feedback string
}

func AcceptCompletion() CompletionDecision { return CompletionDecision{accepted: true} }

// RejectCompletion carries Feedback that is appended as a user message before
// the next model call, so it must be concise, trimmed and non-empty.
func RejectCompletion(feedback string) (CompletionDecision, error) {
	if !run.ValidDiagnostic(feedback) {
		return CompletionDecision{}, fmt.Errorf("%w: completion feedback must be non-empty, trimmed UTF-8 within %d bytes", ErrInvalidCompletionDecision, run.MaxDiagnosticBytes)
	}
	return CompletionDecision{feedback: feedback}, nil
}

func (c CompletionDecision) Accepted() bool { return c.accepted }

func (c CompletionDecision) Feedback() string { return c.feedback }

func (c CompletionDecision) Valid() bool { return c.accepted || c.feedback != "" }

// CompletionValidator decides whether a model or direct-Tool candidate is a
// valid semantic completion. It runs inside the Step and is replayed on
// recovery, so it must be bounded, deterministic and side-effect-free: no I/O,
// clock, randomness, shared mutation or goroutines. Revision covers it. A
// rejected candidate must return actionable Feedback; a finite MaxModelCalls
// remains the hard bound on retry rounds. Evaluation requiring external work
// belongs in a managed child Process, not this callback.
type CompletionValidator func(candidate CompletionCandidate) (CompletionDecision, error)
