// Package workflow composes child Programs into one deterministic Program. Its
// Stages are Transform, Call, Attempt, Switch, First, Fork, Map, and Loop, and
// all of them are one operation: open a batch of children on the current value,
// then finish what came of them into the next. [Compile] freezes the graph and
// its child Programs; the Stage declarations are the only owner of bindings,
// schemas, budgets, and bounds. [Adapt] fits any child Program to another role's
// ports by composing Transform, Call, and Transform.
//
// First, Fork and Map start the next child as soon as a running one ends, up to
// their MaxConcurrency, and Fork and Map keep declaration order in their output.
//
// An Attempt makes whatever became of its child the next value, and a First
// needs one of its children to complete. Every other Stage needs all of them.
// When a child of such a Stage ends without an output its batch starts no other.
// The running ones still finish, so work already admitted ends with a definite
// outcome. A Workflow whose Stage lacks an output it needs fails with the
// earliest declared failure.
//
// The Stages compose into the usual policies. A retry is a Loop whose Body is an
// Attempt, a fallback is a First that runs one Branch at a time, and a Map keeps
// going past a failed item when its Child is an Attempt.
//
// Transform, Switch, Fork, and Loop callbacks run in replayed Steps, so I/O
// belongs in a child Program such as an operation. Persisted state holds only
// progress the graph does not already own, and Restore validates it against the
// compiled graph.
package workflow
