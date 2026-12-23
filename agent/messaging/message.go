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

const messageSignalPrefix = "signal:message:"

func (m Message) signal(effectID run.EffectID) (run.Signal, error) {
	id, err := run.ParseSignalID(messageSignalPrefix + run.ComputeDigest([]byte(effectID.String())).String())
	if err != nil {
		return run.Signal{}, err
	}
	return run.NewSignal(run.SignalConfig{ID: id, Wait: m.WaitKey, Payload: m.Payload})
}
