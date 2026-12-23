// Package planning reaches a goal by planning actions, performing one at a
// time, and observing the world after each. The world is observed and changed
// by child Programs.
//
// The effects of an action are a prediction until the Sensor observes them. An
// action that failed, or whose effects were not observed, is left out of later
// plans. A child whose outcome is Unknown holds the plan until a Host resolves
// it.
package planning
