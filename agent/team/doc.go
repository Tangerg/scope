// Package team runs a coordinator that hands tasks to workers. In each turn,
// the coordinator receives a [Turn] and returns a [Decision], which starts
// tasks, controls running ones, or completes the team.
//
// A failed task or a rejected start is reported to the coordinator. A
// coordinator that fails, or needs more than MaxTurns, fails the team. The team
// ends after all of its tasks have.
package team
