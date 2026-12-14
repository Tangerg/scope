// Package planning separates predicted action semantics from observed reality.
// Goal, Condition, WorldState, Action, and Plan belong to this strategy; the run
// kernel sees only opaque state and declared Effects.
//
// [Compile] freezes the domain, action bindings, and limits. A Planner searches
// deterministically over a Problem inside replayed Steps, while the Sensor and
// ActionExecutors run in Effects and do not affect replay. After each action,
// through an Effect or a child Program, the strategy senses again before
// accepting that its predicted effects hold. Failed or unconfirmed actions are
// excluded from later planning, and an Unknown outcome needs Host resolution
// before planning advances.
package planning
