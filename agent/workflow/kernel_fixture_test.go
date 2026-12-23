package workflow

import (
	"errors"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

func testTurn(step uint64) run.Turn {
	process, _ := run.ParseProcessID("workflow-test")
	return run.Turn{Process: process, Step: step, At: time.Unix(int64(step), 0).UTC()}
}

// answer names a member of a batch and how its child ended.
type answer struct {
	member  string
	outcome string
}

func refused(code string) string {
	return `{"failure":{"kind":"external","code":"` + code + `","message":"refused"}}`
}

// stepThrough restores the Stage before every Step and returns what each Step
// decided. A Step after a cancellation also receives its receipts.
func stepThrough(t *testing.T, stage Stage, input run.Payload, answers ...[]answer) []run.Transition {
	t.Helper()
	definition := mustDefinition(t, "test.batch", stage)
	execution, err := definition.Start(input)
	if err != nil {
		t.Fatal(err)
	}
	turn := testTurn(1)
	transition, err := execution.Step(t.Context(), turn)
	if err != nil {
		t.Fatal(err)
	}
	decided := []run.Transition{transition}
	var point run.RestorePoint
	for _, delivered := range answers {
		state, err := execution.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		point = runtest.RestorePoint(input, state, turn.Process, runtest.OutstandingEffects(point, turn, transition)...)
		if execution, err = definition.Restore(t.Context(), point); err != nil {
			t.Fatal(err)
		}
		turn = testTurn(turn.Step + 1)
		var messages []run.Message
		for receipt := range point.Effects {
			messages = append(messages, run.Completion{Effect: receipt, Outcome: mustSettlement(t)})
		}
		for _, ended := range delivered {
			key, keyErr := stage.childKey(member{id: ended.member})
			child, childErr := turn.Process.Child(key)
			if joined := errors.Join(keyErr, childErr); joined != nil {
				t.Fatal(joined)
			}
			messages = append(messages, run.Exit{Child: child, Termination: mustTermination(t, ended.outcome)})
		}
		if turn.Inbox, err = run.NewInbox(messages...); err != nil {
			t.Fatal(err)
		}
		if transition, err = execution.Step(t.Context(), turn); err != nil {
			t.Fatal(err)
		}
		decided = append(decided, transition)
	}
	return decided
}

func mustSettlement(t *testing.T) run.Settlement {
	t.Helper()
	settlement, err := run.NewSettlement(run.SettlementStatusSucceeded, mustPayload(t, struct{}{}))
	if err != nil {
		t.Fatal(err)
	}
	return settlement
}
