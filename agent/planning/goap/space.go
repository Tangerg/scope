package goap

import (
	"context"
	"iter"
	"slices"

	"github.com/Tangerg/scope/agent/planning"
)

// truths numbers each truth by its index, so a state fits one byte per variable.
var truths = [...]planning.Truth{planning.TruthUnknown, planning.TruthFalse, planning.TruthTrue}

func truthIndex(truth planning.Truth) byte { return byte(slices.Index(truths[:], truth)) }

// A variable is a condition key at least one Action changes. Its effects hold
// the predicted Condition per truth; the zero Condition has no producer.
type variable struct {
	initial byte
	effects [len(truths)]planning.Condition
}

type assignment struct {
	variable int
	truth    byte
}

func holds(state string, assignments []assignment) bool {
	for _, required := range assignments {
		if state[required.variable] != required.truth {
			return false
		}
	}
	return true
}

// A transition is one Action over the variables. The Action still owns what its
// conditions mean: Problem.EvaluatePlan judges the plan a search returns.
type transition struct {
	action        planning.Action
	preconditions []assignment
	effects       []assignment
}

// A state no effect changes is its own successor, which never shortens a route.
func (t *transition) advances(state string) bool {
	return holds(state, t.preconditions) && !holds(state, t.effects)
}

// A searchSpace is a Problem reduced to what a search can change. A state is a
// string with one truth per variable; every other key keeps its initial truth,
// so two states are equal exactly when their world states are.
type searchSpace struct {
	initial     planning.WorldState
	index       map[string]int
	variables   []variable
	transitions []transition
	goal        []assignment
	changed     []planning.Condition // reused by world, which copies what it keeps
}

// newSearchSpace reports false when a goal condition neither holds initially nor
// has a producer. Actions with such a precondition can never apply and are
// dropped; the remaining ones can still be unreachable.
func newSearchSpace(ctx context.Context, problem planning.Problem) (searchSpace, bool, error) {
	s := searchSpace{initial: problem.InitialState(), index: make(map[string]int)}
	actions := 0
	for action := range problem.Actions() {
		actions++
		for effect := range action.Effects() {
			if err := ctx.Err(); err != nil {
				return searchSpace{}, false, err
			}
			s.addEffect(effect)
		}
	}
	goal, reachable := s.resolve(problem.Goal().Conditions())
	if !reachable {
		return searchSpace{}, false, nil
	}
	s.goal = goal
	s.transitions = make([]transition, 0, actions)
	for action := range problem.Actions() {
		if err := ctx.Err(); err != nil {
			return searchSpace{}, false, err
		}
		preconditions, applicable := s.resolve(action.Preconditions())
		if !applicable {
			continue
		}
		effects, _ := s.resolve(action.Effects())
		s.transitions = append(s.transitions, transition{action: action, preconditions: preconditions, effects: effects})
	}
	return s, true, nil
}

func (s *searchSpace) addEffect(effect planning.Condition) {
	index, known := s.index[effect.Key()]
	if !known {
		index = len(s.variables)
		s.index[effect.Key()] = index
		s.variables = append(s.variables, variable{initial: truthIndex(s.initial.Truth(effect.Key()))})
	}
	s.variables[index].effects[truthIndex(effect.Truth())] = effect
}

// resolve drops a condition no Action can change once its initial truth meets
// it, and reports false when a condition can never hold.
func (s *searchSpace) resolve(conditions iter.Seq[planning.Condition]) ([]assignment, bool) {
	var assignments []assignment
	for condition := range conditions {
		index, changes := s.index[condition.Key()]
		if !changes {
			if s.initial.Truth(condition.Key()) != condition.Truth() {
				return nil, false
			}
			continue
		}
		truth := truthIndex(condition.Truth())
		if s.variables[index].initial != truth && !s.variables[index].effects[truth].Valid() {
			return nil, false
		}
		assignments = append(assignments, assignment{variable: index, truth: truth})
	}
	return assignments, true
}

func (s *searchSpace) start() string {
	state := make([]byte, len(s.variables))
	for index, variable := range s.variables {
		state[index] = variable.initial
	}
	return string(state)
}

// world restores the WorldState a Cost callback reads.
func (s *searchSpace) world(state string) (planning.WorldState, error) {
	s.changed = s.changed[:0]
	for index := range s.variables {
		variable := &s.variables[index]
		if truth := state[index]; truth != variable.initial {
			s.changed = append(s.changed, variable.effects[truth])
		}
	}
	return s.initial.Apply(s.changed...)
}
