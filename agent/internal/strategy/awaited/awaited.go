// Package awaited identifies a Step's sole dispatcher Effect and matches
// its settlement when the Step accepts only that Completion.
package awaited

import (
	"encoding/json/jsontext"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

// Single identifies the sole dispatcher Effect of a Step. The index is
// always zero. Only the persisted EffectID needs to carry it.
type Single struct {
	process run.ProcessID
	step    uint64
}

func From(turn run.Turn) Single {
	return Single{process: turn.Process, step: turn.Step}
}

func (s Single) ID() run.EffectID {
	return run.EffectID{Process: s.process, Step: s.step}
}

func (s Single) Valid() bool { return s.ID().Valid() }

func (s *Single) MarshalJSONTo(encoder *jsontext.Encoder) error {
	id := s.ID()
	return id.MarshalJSONTo(encoder)
}

func (s *Single) UnmarshalJSON(data []byte) error {
	var id run.EffectID
	if err := id.UnmarshalJSON(data); err != nil {
		return err
	}
	if id.Index != 0 {
		return fmt.Errorf("%w: a single Effect must occupy index zero", run.ErrInvalidIdentity)
	}
	*s = Single{process: id.Process, step: id.Step}
	return nil
}

// Settlement reads the settlement from messages, which must be
// exactly its Completion. A failed settlement returns its Failure; a
// successful one decodes its payload as T. Every protocol violation wraps
// invalidProtocol.
func (s Single) Settlement[T any](messages []run.Message, invalidProtocol error) (T, *run.Failure, error) {
	var zero T
	if len(messages) != 1 {
		return zero, nil, fmt.Errorf("%w: exactly the awaited Completion is required", invalidProtocol)
	}
	completion, ok := messages[0].(run.Completion)
	if !ok || completion.Effect != s.ID() {
		return zero, nil, fmt.Errorf("%w: message does not settle the awaited Effect", invalidProtocol)
	}
	if failure, failed := completion.Outcome.Failure(); failed {
		return zero, &failure, nil
	}
	value, err := completion.Outcome.Payload().Decode[T]()
	if err != nil {
		return zero, nil, fmt.Errorf("%w: decode settlement: %w", invalidProtocol, err)
	}
	return value, nil, nil
}
