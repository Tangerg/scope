// Package eval measures and judges the results of programs.
//
// An [Evaluator] examines one subject and returns a [Report], and an
// [Assessment] gives it a stable ID. A [Suite] runs the assessments of one
// subject. A [Trial] first runs a [Target] to produce the subject, and an
// [Experiment] runs a suite over a [Dataset].
//
// A [Metric] identifies what was calculated and a [Decision] the rule behind a
// verdict, so a new threshold does not change the metric. An [Execution] can be
// assessed again without running its target.
//
// The caller owns storage, repetition, resumption, and the environment of a
// target.
package eval
