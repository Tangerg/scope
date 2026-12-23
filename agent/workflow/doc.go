// Package workflow composes child Programs into one Program. A Workflow passes
// a value through its Stages. Each Stage runs children on that value and makes
// the next value of their results.
//
// First, Fork, and Map start the next child as soon as one ends, up to their
// MaxConcurrency.
//
// An Attempt outputs whatever became of its child, and a First needs one of its
// children to complete. Any other Stage needs all of them: after one ends
// without an output, the Stage starts no more, waits for those that run, and
// fails the Workflow with the failure of the first child in the order of
// declaration.
//
// A retry is a Loop whose Body is an Attempt. A fallback is a First with a
// MaxConcurrency of one. A Map whose Child is an Attempt continues past a
// failed item.
package workflow
