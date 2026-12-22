// Package workflow composes child Programs into one deterministic Program. Its
// Stages are Transform, Call, Switch, Fork, Map, and Loop, and all of them are
// one operation: open a batch of children on the current value, then finish
// their outputs into the next. [Compile] freezes the graph and its child
// Programs; the Stage declarations are the only owner of bindings, schemas,
// budgets, and bounds. [Adapt] fits any child Program to another role's ports by
// composing Transform, Call, and Transform.
//
// Fork and Map start the next child as soon as a running one ends, up to their
// MaxConcurrency, and keep declaration order in their output. When a child ends
// without an output its batch starts no other. The running ones still finish, so
// work already admitted ends with a definite outcome, and the Workflow then
// fails with the earliest declared failure.
//
// Transform, Switch, Fork, and Loop callbacks run in replayed Steps, so I/O
// belongs in a child Program such as an operation. Persisted state holds only
// progress the graph does not already own, and Restore validates it against the
// compiled graph.
package workflow
