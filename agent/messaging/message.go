package messaging

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
)

var ErrInvalidMessage = errors.New("messaging: invalid message")

// Message is a request to deliver one input to a concrete Process address.
// Recipient and WaitKey must remain bound to this payload across restoration.
// A zero WaitKey addresses no wait, exactly as in [run.Signal].
type Message struct {
	Recipient run.ProcessID `json:"recipient"`
	WaitKey   run.WaitKey   `json:"wait_key,omitzero"`
	Payload   run.Payload   `json:"payload"`
}

func (m Message) Valid() bool {
	return m.Recipient.Valid() && m.Payload.Valid()
}

// Effect freezes the message as one external operation. Multiple recipients
// require independent Effects and independently visible settlements. Delivery
// may repeat under the Effect's identity because the recipient admits each
// SignalID once, and that SignalID derives from the Effect.
func (m Message) Effect() (run.Effect, error) {
	if !m.Valid() {
		return run.Effect{}, ErrInvalidMessage
	}
	payload, err := run.EncodePayload(m)
	if err != nil {
		return run.Effect{}, err
	}
	return run.NewDispatcherEffect(payload, run.EffectPolicy{Replay: run.ReplayPolicySameIdentity})
}

// messageSignalPrefix is persisted in recipient receipts and replay identities.
const messageSignalPrefix = "signal:message:"

// signal derives the SignalID from the sending EffectID, so every replay
// of one Effect presents the recipient with the same identity.
func (m Message) signal(effectID run.EffectID) (run.Signal, error) {
	id, err := run.ParseSignalID(messageSignalPrefix + run.ComputeDigest([]byte(effectID.String())).String())
	if err != nil {
		return run.Signal{}, err
	}
	return run.NewSignal(run.SignalConfig{ID: id, Wait: m.WaitKey, Payload: m.Payload})
}

func decodeMessage(effect run.Effect) (Message, error) {
	input := effect.Payload()
	message, err := input.Decode[Message]()
	if err != nil {
		return Message{}, fmt.Errorf("%w: decode: %w", ErrInvalidMessage, err)
	}
	if !message.Valid() {
		return Message{}, ErrInvalidMessage
	}
	return message, nil
}
