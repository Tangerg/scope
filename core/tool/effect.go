package tool

import "slices"

// Effect states what replaying a call does; it says nothing about concurrent
// calls. A safe tool changes no application state. An idempotent tool
// deduplicates calls with the same IdempotencyKey in a durable backend, even
// when other calls ran between them; assigning the same value twice is not
// enough.
type Effect string

const (
	EffectUnsafe     Effect = ""
	EffectIdempotent Effect = "idempotent"
	EffectSafe       Effect = "safe"
)

func (Effect) JSONSchemaEnum() []string {
	return []string{string(EffectUnsafe), string(EffectIdempotent), string(EffectSafe)}
}

func (e Effect) Valid() bool { return slices.Contains(e.JSONSchemaEnum(), string(e)) }

func (e Effect) Replayable() bool { return e == EffectIdempotent || e == EffectSafe }
