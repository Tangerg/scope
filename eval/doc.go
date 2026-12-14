// Package eval defines subject-agnostic execution and quality evaluation.
//
// # Reports
//
// Evaluator is the atomic scoring contract; a non-nil error makes its Report
// unusable. Score, Measurement, Decision, and feedback are optional outcomes.
// Metric identifies the calculation, and Decision independently identifies the
// policy behind a verdict, so changing a threshold changes the Decision without
// changing the measured quantity. A summary Report is defined by its Details:
// observations pair by the full Metric identity of the summary and every Detail.
// ProjectionEvaluator adapts aggregate subjects to narrow evaluators, and
// CompositeEvaluator computes one weighted score whose Details keep evidence
// without becoming extra observations.
//
// # Assessments and trials
//
// NewAssessment freezes an AssessmentConfig into one identity. Suite.Run keeps
// one AssessmentResult for every declaration, including failures, cancellation,
// and work not started; under ErrorFailFast pending work stops, and under
// ErrorCollect one failure does not cancel the others. Run's own error reports
// only cancellation or a fail-fast stop, so inspect SuiteResult.Err and each
// status.
//
// Dataset owns fixed Case IDs and the FixtureID that changes when inputs,
// references, context, or the case selection change. Target.Run generates and
// returns an Execution receipt whose status is independent of quality; a nil
// Output means no candidate was collected. Trial.Run composes one Case, one
// Target invocation, and one Suite, and reassessing a retained Execution calls
// Suite.Run without invoking the Target again. The Host owns environments,
// persistence, repeats, and resumption.
//
// # Experiments
//
// Experiment evaluates an offline Dataset with bounded concurrency: four cases
// and one assessment at a time by default. NewExperimentReport snapshots collected
// results without running work. ExperimentReport.Compare requires the same
// FixtureID and Case IDs, pairs numeric results by case, assessment, and Metric,
// rounds only the final paired mean, and compares Decisions only under identical
// policy. No significance estimate is implied.
//
// Domain packages implement Evaluator without depending on each other: judge for
// model-backed evaluation, text for generated text, ranking for ranked results,
// trajectory for Agent executions, and swebench for exchanging prediction and
// report files with the official SWE-bench harness.
package eval
