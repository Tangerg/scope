// Package agent instruments Agent runtimes through the official OpenTelemetry
// APIs without letting instrumentation control execution or persistence.
//
// Middleware decorates physical I/O from the outside: Middleware.Store wraps the
// run.Store, measuring Append, Load, and Read, and Middleware.Dispatch spans each
// physical dispatch of every Program, including repeats under the same EffectID,
// and propagates the span to downstream calls. Observer projects the committed
// log into logical spans and metrics: Observer.Consume reads Runtime.Observe and
// returns the last projected LSN, whose persistence the Host owns, so a resumed
// reader continues without re-exporting or fabricating earlier spans.
//
// Logical spans use acknowledged record timestamps and so include recovery
// delays. Prompts, questions, outputs, credentials, and diagnostics never become
// attributes, and IDs appear only on spans, never as metric dimensions. A
// canceled consumer ends unmatched spans as incomplete without claiming that
// the work failed.
package agent
