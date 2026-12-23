// Package otel documents the rules of the packages below it, which instrument
// Scope with OpenTelemetry.
//
// A Middleware wraps a capability and returns its results and errors unchanged.
// It is safe for concurrent use. A panic is recorded and goes on. In a
// configuration, a nil provider selects the global one of OpenTelemetry, and
// the name of a Provider or System is recorded in lower case.
//
// Telemetry never has the content of a request or a response, such as prompts,
// queries, documents, media, transcripts, the names of voices, or the subjects
// of evaluations. An error appears only as error.type, whose value is
// context.canceled, context.deadline_exceeded, panic, the name of a known error
// of the capability, or the type of the Go error. For a model it is also a
// gen_ai.client.operation.exception event.
//
// A stream is measured from the start of its iteration to the end, with the
// time to its first chunk and between chunks. A chunk of chat can have only
// metadata, so the first chunk is not the first token. Known token counts are
// recorded even if a call fails. Cache and reasoning tokens are part of the
// totals.
package otel
