package workflow

import (
	"errors"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/run"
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
	for _, delivered := range answers {
		state, err := execution.Snapshot()
		if err != nil {
			t.Fatal(err)
		}
		if execution, err = definition.Restore(t.Context(), run.RestorePoint{Process: turn.Process, Input: input, State: state}); err != nil {
			t.Fatal(err)
		}
		var messages []run.Message
		for index, effect := range transition.Effects() {
			if _, starts := effect.ChildStart(); !starts {
				messages = append(messages, run.Completion{Effect: turn.EffectID(uint32(index)), Outcome: mustSettlement(t)})
			}
		}
		turn = testTurn(turn.Step + 1)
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
