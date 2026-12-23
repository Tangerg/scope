package goap

import (
	"context"
	"iter"
	"slices"

	"github.com/Tangerg/scope/agent/planning"
)

var truths = [...]planning.Truth{planning.TruthUnknown, planning.TruthFalse, planning.TruthTrue}

func truthIndex(truth planning.Truth) byte { return byte(slices.Index(truths[:], truth)) }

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

type transition struct {
	action        planning.Action
	preconditions []assignment
	effects       []assignment
}

func (t *transition) advances(state string) bool {
	return holds(state, t.preconditions) && !holds(state, t.effects)
}

type searchSpace struct {
	initial     planning.WorldState
	index       map[string]int
	variables   []variable
	transitions []transition
	goal        []assignment
	changed     []planning.Condition
}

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
