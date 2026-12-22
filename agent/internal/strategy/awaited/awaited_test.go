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
