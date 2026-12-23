package team

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
)

func TestTeamRestoreRejectsAnUnreadableState(t *testing.T) {
	runtime, config := validationPrograms(t)
	definition := must(Compile[string, string](runtime.Build(), config)).Definition()
	restore := func(ctx context.Context, state []byte) error {
		_, err := definition.Restore(ctx, run.RestorePoint{
			Process: testTurn(1).Process, Input: input("initial"),
			State: must(run.NewExecutionState(executionStateKind, must(run.ParsePayload(state)))),
		})
		return err
	}
	task := taskState{Request: request("first", config.Workers[0].Program.Descriptor().Name(), "a"), Invocation: child.Unbound()}
	readable := must(jsonv2.Marshal(executionState{WorkingState: input("working"), TurnNumber: 1, ReportedEnds: new(uint64(0)), Tasks: []taskState{task}}))
	if err := restore(t.Context(), readable); err != nil {
		t.Fatalf("a state some Step yields was refused: %v", err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := restore(canceled, readable); !errors.Is(err, context.Canceled) {
		t.Fatalf("a canceled restoration: %v", err)
	}
	open := []byte(`"invocation":"open"`)
	invocation := func(wire string) []byte { return bytes.Replace(readable, open, []byte(`"invocation":`+wire), 1) }
	ended := taskState{Request: task.Request, Invocation: child.Exited(completed("done"))}
	repeated := must(jsonv2.Marshal(executionState{TurnNumber: 1, Tasks: []taskState{task, ended}}))
	for name, state := range map[string][]byte{
		"unknown member":                    []byte(`{"working_state":"initial","turn_number":1,"unknown":true}`),
		"no turn number":                    []byte(`{"working_state":"initial"}`),
		"coordinator without an obligation": []byte(`{"turn_number":1,"coordinator":{}}`),
		"task without its invocation":       bytes.Replace(readable, append([]byte(`,`), open...), nil, 1),
		"task with a null invocation":       invocation(`null`),
		"task naming its own process":       invocation(`{"process":"root/first"}`),
		"two tasks under one key":           repeated,
	} {
		if bytes.Equal(state, readable) {
			t.Fatalf("%s: the sample still holds the readable state", name)
		}
		if err := restore(t.Context(), state); !errors.Is(err, run.ErrInvalidExecutionState) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
