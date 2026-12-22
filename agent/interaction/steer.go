package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/jsonschema"
)

// The admission shape excludes dispatcher results and Tool input responses.
type steerSignal struct {
	Steer steerInput `json:"steer"`
}

type steerInput struct {
	Messages []chat.Message `json:"messages"`
}

func (steerInput) JSONSchemaConstraints() jsonschema.Constraints {
	return jsonschema.Constraints{Properties: map[string]jsonschema.Constraints{
		"messages": {MinItems: new(uint64(minSteerMessages))},
	}}
}

type steerBatch struct {
	Messages  []chat.Message `json:"messages"`
	SignalIDs []run.SignalID `json:"signal_ids"`
}

func (s steerBatch) empty() bool {
	return len(s.Messages) == 0 && len(s.SignalIDs) == 0
}

func (s steerBatch) validate() error {
	if err := validateSteerMessages(s.Messages); err != nil {
		return err
	}
	return validateSteerSignalIDs(s.SignalIDs)
}

// collect adds the guidance of an unaddressed Signal; one addressed to a Wait
// answers a Tool instead. The Runtime admits a SignalID once per Process, so a
// batch needs no further check until a stored one is restored.
func (s *steerBatch) collect(signal run.Signal) error {
	if signal.Wait().Valid() {
		return fmt.Errorf("%w: Signal answers Wait %q", ErrInvalidSteer, signal.Wait())
	}
	envelope, err := signal.Payload().Decode[steerSignal]()
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidSteer, err)
	}
	messages := envelope.Steer.Messages
	if err := validateSteerMessages(messages); err != nil {
		return err
	}
	s.Messages = append(s.Messages, messages...)
	s.SignalIDs = append(s.SignalIDs, signal.ID())
	return nil
}

func validateSteerSignalIDs(ids []run.SignalID) error {
	if len(ids) == 0 {
		return fmt.Errorf("%w: at least one SignalID is required", ErrInvalidSteer)
	}
	seen := make(map[run.SignalID]struct{}, len(ids))
	for index, id := range ids {
		if !id.Valid() {
			return fmt.Errorf("%w: SignalID %d is invalid", ErrInvalidSteer, index)
		}
		if _, duplicate := seen[id]; duplicate {
			return fmt.Errorf("%w: duplicate SignalID %q", ErrInvalidSteer, id.String())
		}
		seen[id] = struct{}{}
	}
	return nil
}

// NewSteerSignal wraps user messages as an unaddressed Signal. The mailbox
// makes steering deduplicated, ordered, and log-visible, so a resumed
// Process sees the same guidance. Steering admitted before a Tool input wait
// remains pending until the Tool batch settles, including admission during the
// Step that enters Waiting.
func NewSteerSignal(id run.SignalID, messages ...chat.Message) (run.Signal, error) {
	if !id.Valid() {
		return run.Signal{}, fmt.Errorf("%w: SignalID is required", ErrInvalidSteer)
	}
	if err := validateSteerMessages(messages); err != nil {
		return run.Signal{}, err
	}
	value, err := run.EncodePayload(steerSignal{Steer: steerInput{Messages: messages}})
	if err != nil {
		return run.Signal{}, err
	}
	return run.NewSignal(run.SignalConfig{ID: id, Payload: value})
}

const minSteerMessages = 1

func validateSteerMessages(messages []chat.Message) error {
	if len(messages) < minSteerMessages {
		return fmt.Errorf("%w: at least one message is required", ErrInvalidSteer)
	}
	for index := range messages {
		message := messages[index]
		if err := message.Validate(); err != nil {
			return fmt.Errorf("%w: message %d: %w", ErrInvalidSteer, index, err)
		}
		if message.Role != chat.RoleUser {
			return fmt.Errorf("%w: message %d must have user role", ErrInvalidSteer, index)
		}
	}
	return nil
}
