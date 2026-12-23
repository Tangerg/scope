package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/jsonschema"
)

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

func steered(turn run.Turn) bool {
	for range turn.Inbox.Signals() {
		return true
	}
	return false
}

func readSteers(inbox run.Inbox) (messages []chat.Message, ids []run.SignalID, err error) {
	for signal := range inbox.Signals() {
		added, err := steerMessages(signal)
		if err != nil {
			return nil, nil, err
		}
		messages, ids = append(messages, added...), append(ids, signal.ID())
	}
	return messages, ids, nil
}

func steerMessages(signal run.Signal) ([]chat.Message, error) {
	envelope, err := signal.Payload().Decode[steerSignal]()
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSteer, err)
	}
	messages := envelope.Steer.Messages
	return messages, validateSteerMessages(messages)
}

// NewSteerSignal returns a Signal that adds user messages to a running
// Interaction. It cancels no work: the next model request carries the messages.
// A process that ends first never reads them. [run.Transition.ConsumedSignals]
// names the Signals that were read.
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
