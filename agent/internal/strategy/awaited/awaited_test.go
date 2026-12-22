package awaited_test

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/run/runtest"
)

var errProtocol = errors.New("test: invalid protocol")

func TestSingleBindsOnlyTheSoleEffectAtIndexZero(t *testing.T) {
	process, err := run.ParseProcessID("root/child")
	if err != nil {
		t.Fatal(err)
	}
	turn := run.Turn{Process: process, Step: 17}
	expected := turn.EffectID(0)
	point := runtest.RestorePoint(run.Payload{}, run.ExecutionState{}, process, expected.Position())
	id, err := awaited.Single(point, errProtocol)
	if err != nil || id != expected {
		t.Fatalf("identity=%v error=%v", id, err)
	}
	for _, ids := range [][]run.EffectPosition{nil, {{}}, {turn.EffectID(1).Position()}, {expected.Position(), turn.EffectID(1).Position()}} {
		point = runtest.RestorePoint(run.Payload{}, run.ExecutionState{}, process, ids...)
		if _, err = awaited.Single(point, errProtocol); !errors.Is(err, errProtocol) {
			t.Errorf("effects %v: %v", ids, err)
		}
	}
}

func TestSettlementReadsOnlyTheAwaitedCompletion(t *testing.T) {
	process, err := run.ParseProcessID("root")
	if err != nil {
		t.Fatal(err)
	}
	effect := run.Turn{Process: process, Step: 1}.EffectID(0)
	other := run.Turn{Process: process, Step: 1}.EffectID(1)
	payload, err := run.EncodePayload(7)
	if err != nil {
		t.Fatal(err)
	}
	succeeded, err := run.NewSettlement(run.SettlementStatusSucceeded, payload)
	if err != nil {
		t.Fatal(err)
	}
	failure, err := run.NewFailure(run.FailureKindExternal, "test.failed", "refused")
	if err != nil {
		t.Fatal(err)
	}
	failed, err := run.NewFailedSettlement(failure, run.Payload{})
	if err != nil {
		t.Fatal(err)
	}

	inbox := func(messages ...run.Message) run.Inbox {
		t.Helper()
		delivery, admissionErr := run.NewInbox(messages...)
		if admissionErr != nil {
			t.Fatal(admissionErr)
		}
		return delivery
	}
	value, settledFailure, err := awaited.Settlement[int](effect, inbox(run.Completion{Effect: effect, Outcome: succeeded}), errProtocol)
	if err != nil || settledFailure != nil || value != 7 {
		t.Fatalf("success = %d, %v, %v", value, settledFailure, err)
	}
	_, settledFailure, err = awaited.Settlement[int](effect, inbox(run.Completion{Effect: effect, Outcome: failed}), errProtocol)
	if err != nil || settledFailure == nil || *settledFailure != failure {
		t.Fatalf("failure = %v, %v", settledFailure, err)
	}
	signalID, err := run.ParseSignalID("unexpected")
	if err != nil {
		t.Fatal(err)
	}
	signal, err := run.NewSignal(run.SignalConfig{ID: signalID, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	for name, messages := range map[string][]run.Message{
		"none":         nil,
		"two":          {run.Completion{Effect: effect, Outcome: succeeded}, run.Completion{Effect: effect, Outcome: succeeded}},
		"other effect": {run.Completion{Effect: other, Outcome: succeeded}},
		"signal":       {signal},
	} {
		if _, _, err := awaited.Settlement[int](effect, inbox(messages...), errProtocol); !errors.Is(err, errProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := awaited.Settlement[string](effect, inbox(run.Completion{Effect: effect, Outcome: succeeded}), errProtocol); !errors.Is(err, errProtocol) {
		t.Errorf("undecodable payload: %v", err)
	}
}
