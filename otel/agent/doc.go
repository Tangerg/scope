// Package agent instruments agent runs by the rules of
// [github.com/Tangerg/scope/otel].
//
// A [Middleware] measures what a [run.Runtime] does: the operations of its
// store, every dispatch, and tool searches. An [Observer] reads the log of a
// run and records its processes and effects, with the times of the log. These
// spans therefore include the time before a recovery.
//
// IDs are attributes of spans and never of metrics.
package agent
