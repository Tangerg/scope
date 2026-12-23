package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// Artifact is the output of one successful Delegate call.
type Artifact struct{ record artifactRecord }

// ModelCallSequence and ToolCallID identify the call.
func (a Artifact) ModelCallSequence() uint64 { return a.record.ModelCallSequence }

func (a Artifact) ToolCallID() string { return a.record.ToolCallID }

func (a Artifact) DelegateName() string { return a.record.DelegateName }

func (a Artifact) Output() run.Payload { return a.record.Output }

// CompletionCandidate is the output an Interaction is about to complete with.
type CompletionCandidate struct {
	workingContext *chat.Request
	output         Output
	artifacts      []artifactRecord
}

// WorkingContext returns a copy of the model context the candidate answers. It
// does not contain the candidate.
func (c CompletionCandidate) WorkingContext() *chat.Request {
	return c.workingContext.Clone()
}

func (c CompletionCandidate) Output() Output { return c.output.clone() }

// Artifacts returns the outputs of all successful Delegate calls so far, in the
// order the model made the calls.
func (c CompletionCandidate) Artifacts() []Artifact {
	values := make([]Artifact, len(c.artifacts))
	for index, record := range c.artifacts {
		values[index] = Artifact{record: record}
	}
	return values
}

// CompletionDecision is the result of a CompletionValidator. The zero value is
// invalid.
type CompletionDecision struct {
	accepted bool
	feedback string
}

func AcceptCompletion() CompletionDecision { return CompletionDecision{accepted: true} }

// RejectCompletion sends feedback to the model as a user message and asks it
// for another completion. Feedback is trimmed and non-empty.
func RejectCompletion(feedback string) (CompletionDecision, error) {
	if !run.ValidDiagnostic(feedback) {
		return CompletionDecision{}, fmt.Errorf("%w: completion feedback must be non-empty, trimmed UTF-8 within %d bytes", ErrInvalidCompletionDecision, run.MaxDiagnosticBytes)
	}
	return CompletionDecision{feedback: feedback}, nil
}

func (c CompletionDecision) Accepted() bool { return c.accepted }

func (c CompletionDecision) Feedback() string { return c.feedback }

func (c CompletionDecision) Valid() bool { return c.accepted || c.feedback != "" }

// CompletionValidator decides whether a candidate ends the Interaction.
// MaxModelCalls bounds how often it can reject one. It keeps the rules for Step
// callbacks of [github.com/Tangerg/scope/agent].
type CompletionValidator func(candidate CompletionCandidate) (CompletionDecision, error)
