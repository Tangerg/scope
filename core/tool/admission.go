package tool

import (
	"fmt"
	"unicode/utf8"
)

// IdempotencyKey names one logical call across its replays and continuations,
// so that a backend can deduplicate them. It is opaque and may be sent to third
// parties. It is empty when the caller has no durable identity for the call.
type IdempotencyKey string

// Admission is what the runtime, never the model, states about a call.
type Admission struct {
	IdempotencyKey IdempotencyKey
	// Continuation answers the [InputRequest] of this same call. It is nil for
	// a new call.
	Continuation *Continuation
}

func (a Admission) validate() error {
	if !utf8.ValidString(string(a.IdempotencyKey)) {
		return fmt.Errorf("%w: idempotency key is not valid UTF-8", ErrInvalidInvocation)
	}
	if a.Continuation != nil && !a.Continuation.valid() {
		return fmt.Errorf("%w: invalid continuation", ErrInvalidInvocation)
	}
	return nil
}
