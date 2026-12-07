package run

import "context"

// Definition and Execution perform no external I/O. Their inputs contain every
// fact needed to replay a Step; clocks, randomness and Host context values must
// not influence a transition. Each restored transition is checked against its log.
// The Runtime calls Start only with input that satisfies the Descriptor's input
// schema, so Start validates only what that schema cannot express.
type Definition interface {
	// Descriptor supplies the contract at bind time. The resulting Program owns it.
	Descriptor() Descriptor
	Start(input Payload) (Execution, error)
	Restore(ctx context.Context, state ExecutionState) (Execution, error)
}

// ResolutionValidator checks a definite outcome that replaces an Unknown
// against the original dispatcher Effect. The Runtime checks host and
// redispatched resolutions before committing them and again on log replay.
// Validation must be deterministic, bounded, and free of I/O and side effects.
type ResolutionValidator interface {
	ValidateResolution(Effect, Settlement) error
}

// Execution is single-use past a failed Step: once Step returns an error, or
// returns a Transition the Runtime rejects, the Runtime ends the Process and
// never calls Step or Snapshot on that Execution again. Step may therefore
// mutate its state before it fails; it needs no rollback. A Complete or Fail
// Transition is likewise the Execution's last: its state is never stepped,
// snapshotted or restored again, so an Execution records no finished phase.
type Execution interface {
	Step(ctx context.Context, turn Turn) (Transition, error)
	Snapshot() (ExecutionState, error)
}

// Turn is what the Runtime delivers to one Step. A delivered Turn is Valid:
// its Signals were admitted and its Completions and Exits were committed, so
// a Step checks only that each message answers something it awaits.
type Turn struct {
	Process  ProcessID
	Step     uint64
	Messages []Message
}

// EffectID is the identity the Runtime gives the Effect at index in the
// Transition this Step returns. A Step that records an Effect's identity in
// its state names it here before the Runtime commits it.
func (t Turn) EffectID(index uint32) EffectID {
	return EffectID{Process: t.Process, Step: t.Step, Index: index}
}

// NextEffectID is the identity of the Effect a Step appends after effects.
func (t Turn) NextEffectID(effects []Effect) EffectID {
	return t.EffectID(uint32(len(effects)))
}

func (t Turn) Valid() bool {
	if !t.Process.Valid() || t.Step == 0 {
		return false
	}
	for _, message := range t.Messages {
		switch value := message.(type) {
		case Signal:
			if !value.Valid() {
				return false
			}
		case Completion:
			if !value.Valid() {
				return false
			}
		case Exit:
			if !value.Valid() {
				return false
			}
		default:
			return false
		}
	}
	return true
}
