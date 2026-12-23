// Package eval defines subject-agnostic execution and quality evaluation.
//
// An [Evaluator] is the atomic scoring contract, and an [Assessment] binds one
// to a stable identity. A [Suite] runs independent Assessments over one
// subject, a [Trial] adds the [Target] invocation that produces the subject,
// and an [Experiment] runs a Suite over a fixed [Dataset].
//
// Execution, measurement, and judgment stay separate facts. An [Execution]
// records how a Target stopped, a [Metric] identifies a calculation, and a
// [Decision] identifies the policy behind a verdict, so changing a threshold
// never changes the measured quantity, and a retained Execution can be
// reassessed without invoking the Target again.
//
// The Host owns environments, persistence, repeats, and resumption. Domain
// packages implement Evaluator without depending on each other.
package eval
