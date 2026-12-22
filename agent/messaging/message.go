package messaging

import "github.com/Tangerg/scope/agent/run"

// Message is one input for a concrete Process address. A zero WaitKey addresses
// no wait, exactly as in [run.Signal].
type Message struct {
	Recipient run.ProcessID `json:"recipient"`
	WaitKey   run.WaitKey   `json:"wait_key,omitzero"`
	Payload   run.Payload   `json:"payload"`
}

// Receipt is the successful admission of one Message. It establishes delivery,
// not the receiver's committed consumption, and names only what the Message
// does not: the SignalID the recipient admitted.
type Receipt struct {
	SignalID run.SignalID `json:"signal_id"`
}

// messageSignalPrefix is persisted in recipient receipts and replay identities.
const messageSignalPrefix = "signal:message:"

// signal derives the SignalID from the sending EffectID, so every replay
// of one delivery presents the recipient with the same identity.
func (m Message) signal(effectID run.EffectID) (run.Signal, error) {
	id, err := run.ParseSignalID(messageSignalPrefix + run.ComputeDigest([]byte(effectID.String())).String())
	if err != nil {
		return run.Signal{}, err
	}
	return run.NewSignal(run.SignalConfig{ID: id, Wait: m.WaitKey, Payload: m.Payload})
}
