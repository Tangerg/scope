// Package planning separates predicted action semantics from observed reality.
// Goal, Condition, WorldState, Action, and Plan belong to this strategy. What
// observes and changes the world are child Programs, so their replay, failure
// and capability rules stay their own; package operation makes one from a
// single call.
//
// [Compile] freezes the domain, the bound Programs, and the limits. A Planner
// searches deterministically over a Problem inside replayed Steps. The Sensor
// reports one complete WorldState before the first plan and again after every
// attempt, because only an observation establishes an action's predicted
// effects. Failed or unconfirmed actions are excluded from later planning. A
// child whose outcome is Unknown holds the plan until a Host resolves it.
package planning
