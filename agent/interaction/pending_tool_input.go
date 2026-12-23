package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
)

// PendingToolInput is a question of a tool that awaits an answer.
type PendingToolInput struct {
	processID run.ProcessID
	wait      run.Wait
}

func (p PendingToolInput) WaitID() run.WaitID                { return p.wait.Key.ID(p.processID) }
func (p PendingToolInput) Prompt() run.Payload               { return p.wait.Question }
func (p PendingToolInput) ResponseSchema() jsonschema.Schema { return p.wait.AnswerSchema }

func (p PendingToolInput) Valid() bool {
	return p.processID.Valid() && p.wait.Valid() && p.wait.Question.Valid() && p.wait.AnswerSchema.Valid()
}

// ResponseSignal returns the Signal that answers the question, after checking
// response with [run.Wait.AdmitAnswer].
func (p PendingToolInput) ResponseSignal(id run.SignalID, response run.Payload) (run.Signal, error) {
	if !p.Valid() || !id.Valid() {
		return run.Signal{}, fmt.Errorf("%w: an open question and a SignalID are required", ErrInvalidPendingToolInput)
	}
	response, err := p.wait.AdmitAnswer(response)
	if err != nil {
		return run.Signal{}, err
	}
	return run.NewSignal(run.SignalConfig{ID: id, Wait: p.wait.Key, Payload: response})
}

// PendingToolInputs returns the open questions of the processes in inspection
// that run program.
func PendingToolInputs[I, O any](program run.Program[I, O], inspection run.TreeInspection) []PendingToolInput {
	var pending []PendingToolInput
	for _, process := range inspection.Processes {
		if process.Program != program.Ref() {
			continue
		}
		for _, wait := range process.Waits {
			pending = append(pending, PendingToolInput{processID: process.ID, wait: wait})
		}
	}
	return pending
}
