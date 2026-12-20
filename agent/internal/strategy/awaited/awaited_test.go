package awaited_test

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/strategy/awaited"
	"github.com/Tangerg/scope/agent/run"
)

var errProtocol = errors.New("test: invalid protocol")

func TestSinglePersistsTheDeclaredEffectID(t *testing.T) {
	process, err := run.ParseProcessID("root/child")
	if err != nil {
		t.Fatal(err)
	}
	turn := run.Turn{Process: process, Step: 17}
	pending := awaited.From(turn)
	wire, err := jsonv2.Marshal(pending)
	if err != nil {
		t.Fatal(err)
	}
	var id run.EffectID
	if err = jsonv2.Unmarshal(wire, &id); err != nil || id != turn.EffectID(0) {
		t.Fatalf("wire changed the declared EffectID: %v, %v", id, err)
	}
	var restored awaited.Single
	if err = jsonv2.Unmarshal(wire, &restored); err != nil || restored != pending {
		t.Fatalf("restore changed the pending Effect: %v, %v", restored, err)
	}
	wrong, err := jsonv2.Marshal(turn.EffectID(1))
	if err != nil {
		t.Fatal(err)
	}
	if err = jsonv2.Unmarshal(wrong, &restored); !errors.Is(err, run.ErrInvalidIdentity) || restored != pending {
		t.Fatalf("another slot replaced the pending Effect or returned the wrong error: %v", err)
	}
}

func TestSettlementReadsOnlyTheAwaitedCompletion(t *testing.T) {
	process, err := run.ParseProcessID("root")
	if err != nil {
		t.Fatal(err)
	}
	pending := awaited.From(run.Turn{Process: process, Step: 1})
	effect := pending.ID()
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
	value, settledFailure, err := pending.Settlement[int](inbox(run.Completion{Effect: effect, Outcome: succeeded}), errProtocol)
	if err != nil || settledFailure != nil || value != 7 {
		t.Fatalf("success = %d, %v, %v", value, settledFailure, err)
	}
	_, settledFailure, err = pending.Settlement[int](inbox(run.Completion{Effect: effect, Outcome: failed}), errProtocol)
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
		if _, _, err := pending.Settlement[int](inbox(messages...), errProtocol); !errors.Is(err, errProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := pending.Settlement[string](inbox(run.Completion{Effect: effect, Outcome: succeeded}), errProtocol); !errors.Is(err, errProtocol) {
		t.Errorf("undecodable payload: %v", err)
	}
}
