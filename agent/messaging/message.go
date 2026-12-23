package messaging

import "github.com/Tangerg/scope/agent/run"

// Message is one Signal to deliver. A zero WaitKey names no Wait, as in
// [run.Signal].
type Message struct {
	Recipient run.ProcessID `json:"recipient"`
	WaitKey   run.WaitKey   `json:"wait_key,omitzero"`
	Payload   run.Payload   `json:"payload"`
}

// Receipt reports that the recipient admitted the Message. It does not mean
// that the recipient has read it.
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
