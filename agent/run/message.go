package run

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
)

var (
	ErrInvalidMessage = errors.New("run: invalid message")
	ErrSignalRejected = errors.New("run: signal rejected")
	ErrSignalConflict = errors.New("run: signal identity conflict")
)

type Message interface{ message() }

type Signal struct {
	ID      SignalID `json:"id"`
	Wait    WaitKey  `json:"wait,omitzero"`
	Payload Payload  `json:"payload"`
}

func (Signal) message()      {}
func (s Signal) Valid() bool { return s.ID.Valid() && s.Payload.Valid() }

// digest is taken only of admitted or validated Signals, and a valid Signal
// always encodes, so the encoding error cannot occur.
func (s Signal) digest() Digest { encoded, _ := jsonv2.Marshal(s); return ComputeDigest(encoded) }

func (s Signal) receipt() SignalReceipt {
	return SignalReceipt{ID: s.ID, Wait: s.Wait, Digest: s.digest()}
}

func (s Signal) equal(other Signal) bool {
	return s.ID == other.ID && s.Wait == other.Wait && s.Payload.Equal(other.Payload)
}

// SignalReceipt identifies an admitted signal after its payload leaves the
// inbox. An addressed receipt also closes its WaitKey for the life of the log.
type SignalReceipt struct {
	ID     SignalID `json:"id"`
	Wait   WaitKey  `json:"wait,omitzero"`
	Digest Digest   `json:"digest"`
}

type signalReceipts struct {
	byID   map[SignalID]SignalReceipt
	byWait map[WaitKey]SignalID
}

func (s *signalReceipts) add(receipt SignalReceipt) {
	if s.byID == nil {
		s.byID = make(map[SignalID]SignalReceipt)
	}
	s.byID[receipt.ID] = receipt
	if receipt.Wait.Valid() {
		if s.byWait == nil {
			s.byWait = make(map[WaitKey]SignalID)
		}
		s.byWait[receipt.Wait] = receipt.ID
	}
}

type Completion struct {
	Effect  EffectID   `json:"effect"`
	Outcome Settlement `json:"outcome"`
}

func (Completion) message() {}

func (c Completion) Valid() bool {
	return c.Effect.Valid() && c.Outcome.Valid() && c.Outcome.Status() != SettlementStatusUnknown
}

type Exit struct {
	Child       ProcessID   `json:"child"`
	Termination Termination `json:"termination"`
}

func (Exit) message()      {}
func (e Exit) Valid() bool { return e.Child.Valid() && e.Termination.Valid() }

// Message has value receivers, so pointers also satisfy the interface.
// Only the three value forms can be delivered or retained in an inbox.
func validMessage(message Message) bool {
	switch value := message.(type) {
	case Signal:
		return value.Valid()
	case Completion:
		return value.Valid()
	case Exit:
		return value.Valid()
	default:
		return false
	}
}

type Inbox []Message

func (i Inbox) MarshalJSON() ([]byte, error) {
	wire := make([]messageWire, len(i))
	for index, message := range i {
		if !validMessage(message) {
			return nil, ErrInvalidMessage
		}
		switch value := message.(type) {
		case Signal:
			wire[index].Signal = &value
		case Completion:
			wire[index].Completion = &value
		case Exit:
			wire[index].Exit = &value
		}
	}
	return jsonv2.Marshal(wire)
}

func (i *Inbox) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[[]messageWire](data)
	if err != nil {
		return err
	}
	value := make(Inbox, len(wire))
	for index, item := range wire {
		if !jsonwire.ExactlyOne(item.Signal != nil, item.Completion != nil, item.Exit != nil) {
			return fmt.Errorf("%w: exactly one message variant is required", ErrInvalidMessage)
		}
		switch {
		case item.Signal != nil:
			value[index] = *item.Signal
		case item.Completion != nil:
			value[index] = *item.Completion
		default:
			value[index] = *item.Exit
		}
		if !validMessage(value[index]) {
			return ErrInvalidMessage
		}
	}
	*i = value
	return nil
}

type messageWire struct {
	Signal     *Signal     `json:"signal,omitzero"`
	Completion *Completion `json:"completion,omitzero"`
	Exit       *Exit       `json:"exit,omitzero"`
}

type signalBatch []Signal

func (s signalBatch) validate() error {
	if len(s) == 0 {
		return ErrInvalidMessage
	}
	ids := make(map[SignalID]struct{}, len(s))
	waits := make(map[WaitKey]struct{})
	for _, signal := range s {
		if !signal.Valid() {
			return ErrInvalidMessage
		}
		if _, duplicate := ids[signal.ID]; duplicate {
			return ErrSignalConflict
		}
		ids[signal.ID] = struct{}{}
		if signal.Wait.Valid() {
			if _, duplicate := waits[signal.Wait]; duplicate {
				return ErrSignalConflict
			}
			waits[signal.Wait] = struct{}{}
		}
	}
	return nil
}

func (s signalBatch) unadmitted(receipts signalReceipts) ([]Signal, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	var fresh []Signal
	for _, signal := range s {
		if receipt, exists := receipts.byID[signal.ID]; exists {
			if receipt.Digest != signal.digest() {
				return nil, ErrSignalConflict
			}
		} else {
			fresh = append(fresh, signal)
		}
	}
	return fresh, nil
}
