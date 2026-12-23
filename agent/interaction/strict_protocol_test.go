package interaction

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

func TestDefinitionRestoreRejectsUnknownCoreMembers(t *testing.T) {
	definition, err := newDefinition(Config{
		Name: "strict.restore", Description: "Restore current protocol values", MaxModelCalls: run.NewQuota(1),
	})
	if err != nil {
		t.Fatal(err)
	}
	input, err := run.EncodePayload(Input{
		Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("question"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	execution, err := definition.Start(input)
	if err != nil {
		t.Fatal(err)
	}
	advance(t, execution, 1, steer(t, "guidance"))
	snapshot, err := execution.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if _, restoreErr := definition.Restore(t.Context(), run.RestorePoint{Process: testTurn(1).Process, Input: input, State: snapshot}); restoreErr != nil {
		t.Fatalf("restore valid snapshot: %v", restoreErr)
	}
	for name, marker := range map[string]string{
		"conversation": `"conversation":{`,
		"part":         `"parts":[{`,
	} {
		t.Run(name, func(t *testing.T) {
			payload := string(snapshot.Payload().JSON())
			if !strings.Contains(payload, marker) {
				t.Fatalf("snapshot is missing %s", marker)
			}
			payload = strings.Replace(payload, marker, marker+`"unexpected":true,`, 1)
			invalid, stateErr := run.NewExecutionState(snapshot.Kind(), must(run.ParsePayload(json.RawMessage(payload))))
			if stateErr != nil {
				t.Fatal(stateErr)
			}
			if _, restoreErr := definition.Restore(t.Context(), run.RestorePoint{Process: testTurn(1).Process, Input: input, State: invalid}); !errors.Is(restoreErr, run.ErrInvalidExecutionState) || !errors.Is(restoreErr, jsonv2.ErrUnknownName) {
				t.Fatalf("restore error = %v, want invalid state with unknown object member", restoreErr)
			}
		})
	}
}
