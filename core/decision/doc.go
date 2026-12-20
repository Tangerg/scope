// Package decision evaluates one input against named questions and returns
// typed answers. A predicate yields the estimated probability of yes, a
// choice selects one named option, and a score estimates a position on an
// ordered rubric. Application thresholds belong to the caller.
//
// [NewRequest] snapshots a JSON string, object, or array and the questions.
// Copies share that rubric. Set [Request.Options] on each call's copy.
// A [Response] contains one answer per question in request order. A refusal
// occupies its question's answer position. A missing answer makes the
// response invalid.
package decision
