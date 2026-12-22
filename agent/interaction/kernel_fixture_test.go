package interaction

import (
	"encoding/json"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

func testTurn(step uint64) run.Turn {
	process, _ := run.ParseProcessID("interaction-test")
	return run.Turn{Process: process, Step: step}
}

func testPayload() run.Payload { return mustValue(run.EncodePayload(testInput())) }

// recordedProgress is the record of an Interaction started with testInput that
// has added no message since.
func recordedProgress(progress executionProgress) executionRecord {
	return executionRecord{Conversation: messageChange{Keep: uint64(len(testInput().Messages))}, executionProgress: progress}
}

func recordPoint(record executionRecord, effects ...run.EffectPosition) run.RestorePoint {
	return statePoint(mustValue(run.NewExecutionState(executionStateKind, record)), effects...)
}

func statePoint(state run.ExecutionState, effects ...run.EffectPosition) run.RestorePoint {
	return runtest.RestorePoint(testPayload(), state, testTurn(1).Process, effects...)
}

// sentRequest is what current hands its Dispatcher for the model call it
// declared as effect.
func sentRequest(t testing.TB, current run.Execution, effect run.EffectID) *chat.Request {
	t.Helper()
	sent, ok := current.(run.OperandSource).Operand(effect).(*chat.Request)
	if !ok {
		t.Fatalf("%s is not a model call in flight", effect)
	}
	return sent
}

func offeredRequest(t testing.TB, current run.Execution, effect run.EffectID) *chat.Request {
	t.Helper()
	offered, ok := current.(run.OperandSource).Operand(effect).(modelRequest)
	if !ok {
		t.Fatalf("%s is not a preparation in flight", effect)
	}
	return offered.offer(current.(*execution).definition, nil)
}

func wholeContext(input Input, tools ...tool.Definition) contextChange {
	return contextChange{messageChange: messageChange{Messages: input.Messages}, Offering: &offering{Options: input.Options, Tools: tools}}
}

func newInputRequest(prompt, schema, state json.RawMessage) (tool.InputRequest, error) {
	contract, err := jsonschema.Parse(schema)
	if err != nil {
		return tool.InputRequest{}, err
	}
	return tool.NewInputRequest(tool.InputRequestConfig{Prompt: prompt, ResponseSchema: contract, ContinuationState: state})
}
