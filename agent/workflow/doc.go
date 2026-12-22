// Package workflow composes deterministic orchestration from Call, Transform,
// Switch, Fork, Map, and Loop stages. [Compile] freezes the graph and its child
// Programs; the stage declarations are the only owner of bindings, schemas,
// budgets, and bounds. [Adapt] fits any child Program to another role's ports by
// composing Transform, Call, and Transform.
//
// A Call, Switch, or Loop hands its current value to the child it starts, and
// only the child's outcome feeds the next stage. Fork and Map keep declaration
// order in their output while admitting bounded windows of child work; a window
// drains before the workflow adopts its results, propagates a failure, or starts
// another. Transform, Switch, Fork, and Loop callbacks run in replayed Steps, so
// I/O belongs in a child Program such as an operation. Persisted state holds
// only progress the graph does not already own, and Restore validates it
// against the compiled graph.
package workflow
