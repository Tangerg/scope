package planning

import (
	"errors"
	"testing"
)

func TestConditionRequiresAQualifiedKeyAndAKnownTruth(t *testing.T) {
	for _, invalid := range []struct {
		key   string
		truth Truth
	}{
		{"", TruthTrue},
		{"world.ready", TruthUnknown},
		{"world.ready", Truth("maybe")},
	} {
		if _, err := NewCondition(invalid.key, invalid.truth); !errors.Is(err, ErrInvalidCondition) {
			t.Fatalf("NewCondition(%q, %q) error = %v", invalid.key, invalid.truth, err)
		}
	}
}

func TestActionApplicabilityFollowsItsPreconditions(t *testing.T) {
	action := mustAction(t, ActionConfig{
		Name:          "scope.test.gather",
		Description:   "gathers the required input",
		Preconditions: []Condition{mustCondition(t, "input.available", TruthTrue)},
		Effects:       []Condition{mustCondition(t, "input.gathered", TruthTrue)},
	})

	satisfied := mustWorldState(t, mustCondition(t, "input.available", TruthTrue))
	next, ok := action.Predict(satisfied)
	if !action.Applicable(satisfied) || !ok || next.Truth("input.gathered") != TruthTrue || satisfied.Truth("input.gathered") != TruthUnknown {
		t.Fatal("the applicable Action did not predict an independent successor")
	}
	if again, ok := action.Predict(next); !ok || again.Key() != next.Key() {
		t.Fatal("already satisfied effects made the Action inapplicable")
	}

	for _, source := range []WorldState{mustWorldState(t, mustCondition(t, "input.available", TruthFalse)), {}} {
		if result, ok := action.Predict(source); action.Applicable(source) || ok || result.Key() != source.Key() {
			t.Fatal("a contradicted or unknown precondition produced a successor")
		}
	}
	if result, ok := (Action{}).Predict(satisfied); ok || result.Key() != satisfied.Key() {
		t.Fatal("the zero Action changed the source")
	}
}

func TestNewGoalRequiresAtLeastOneCondition(t *testing.T) {
	_, err := NewGoal(GoalConfig{
		Name:        "scope.test.answered",
		Description: "the question is answered",
	})
	if !errors.Is(err, ErrInvalidGoal) {
		t.Fatalf("NewGoal error = %v, want ErrInvalidGoal", err)
	}
}
