package run

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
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

func (s Signal) receipt() (SignalReceipt, error) {
	// A payload at the JSON nesting limit may not fit inside its envelope.
	encoded, err := jsonv2.Marshal(s)
	if err != nil {
		return SignalReceipt{}, fmt.Errorf("%w: encode signal: %w", ErrInvalidMessage, err)
	}
	return SignalReceipt{ID: s.ID, Wait: s.Wait, Digest: ComputeDigest(encoded)}, nil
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

func (s SignalReceipt) confirm(signal Signal) error {
	candidate, err := signal.receipt()
	if err != nil {
		return err
	}
	if candidate != s {
		return ErrSignalConflict
	}
	return nil
}

type signalReceipts struct {
	byID   map[SignalID]SignalReceipt
	byWait map[WaitKey]SignalID
}

func (s signalReceipts) answered(wait WaitKey) bool {
	return wait.Valid() && s.byWait[wait].Valid()
}

// An exact retry is acknowledged without appending. A second committed
// record for the same ID or wait is therefore invalid regardless of payload.
func (s *signalReceipts) record(signal Signal) error {
	if _, exists := s.byID[signal.ID]; exists || s.answered(signal.Wait) {
		return ErrSignalConflict
	}
	receipt, err := signal.receipt()
	if err != nil {
		return err
	}
	s.index(receipt)
	return nil
}

func (s *signalReceipts) index(receipt SignalReceipt) {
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

// Inbox is an immutable, ordered delivery. Its zero value is empty. Strategies
// and log visitors may retain the whole delivery or individual messages.
type Inbox struct {
	messages []Message
}

// NewInbox snapshots admitted message values for a host-constructed Turn.
func NewInbox(messages ...Message) (Inbox, error) {
	for _, message := range messages {
		if !validMessage(message) {
			return Inbox{}, ErrInvalidMessage
		}
	}
	return Inbox{messages: slices.Clone(messages)}, nil
}

func (i Inbox) prefix(count uint32) Inbox {
	// A zero-length slice would still retain every queued payload.
	if count == 0 {
		return Inbox{}
	}
	return Inbox{messages: i.messages[:count:count]}
}

func (i Inbox) Len() int             { return len(i.messages) }
func (i Inbox) At(index int) Message { return i.messages[index] }

func (i Inbox) All(yield func(int, Message) bool) {
	for index, message := range i.messages {
		if !yield(index, message) {
			return
		}
	}
}

func (i *Inbox) MarshalJSONTo(encoder *jsontext.Encoder) error {
	wire := make([]messageWire, i.Len())
	for index, message := range i.messages {
		switch value := message.(type) {
		case Signal:
			wire[index].Signal = &value
		case Completion:
			wire[index].Completion = &value
		case Exit:
			wire[index].Exit = &value
		}
	}
	return jsoncodec.Encode(encoder, &wire)
}

func (i *Inbox) UnmarshalJSON(data []byte) error {
	wire, err := jsonwire.Decode[[]messageWire](data)
	if err != nil {
		return err
	}
	value := make([]Message, len(wire))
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
	*i = Inbox{messages: value}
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
		if !claim(ids, signal.ID) || signal.Wait.Valid() && !claim(waits, signal.Wait) {
			return ErrSignalConflict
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
			if err := receipt.confirm(signal); err != nil {
				return nil, err
			}
		} else {
			fresh = append(fresh, signal)
		}
	}
	return fresh, nil
}
