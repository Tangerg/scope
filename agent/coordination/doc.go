// Package coordination compiles bounded coordination policies into ordinary
// Programs. [Config.Policy] selects [InputGate], [Deadline], or [FirstSuccess],
// and [Compile] is their only construction path.
//
// InputGate opens one local Wait and returns its admitted answer under
// AnswerSchema; a new question needs a new gate identity. Deadline dispatches one
// absolute deadline with SameIdentity replay. FirstSuccess settles every
// candidate start, selects an acceptable result (ties within one input window
// follow declaration order), cancels the rest, and consumes every Exit before
// returning the winner.
package coordination
