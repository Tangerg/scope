// Package eval adapts Scope evaluation calls to the official OpenTelemetry
// tracing and metrics APIs. The eval module does not import OpenTelemetry; this
// module decorates it from outside so a core-only consumer never inherits the
// telemetry dependency.
//
// Only the metric namespace, name, verdict, decision policy, and score become
// attributes; the subject value is never recorded. A panicking evaluator ends
// the observation and re-panics the original value unchanged.
package eval
