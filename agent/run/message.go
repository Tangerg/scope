package run

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var (
	ErrInvalidMessage = errors.New("run: invalid message")
	ErrSignalRejected = errors.New("run: signal rejected")
	ErrSignalConflict = errors.New("run: signal identity conflict")
)

// Message answers something a Step awaits. A Completion names the Effect it
// settles, a Signal the wait it answers. A child start is answered by exactly
// one message that names the child: its Exit, or the StartRejection of a start that
// never produced a process. A successful start alone delivers nothing, because
// its parent already knows the child it declared.
type Message interface{ message() }

// SignalConfig specifies a delivery and its idempotency key.
// A zero Wait addresses the process directly.
type SignalConfig struct {
	ID      SignalID `json:"id"`
	Wait    WaitKey  `json:"wait,omitzero"`
	Payload Payload  `json:"payload"`
}

// Signal is an immutable message. Reuse it across retries to confirm the
// original receipt without re-encoding or hashing the payload again.
type Signal struct {
	receipt SignalReceipt
	payload Payload
}

func NewSignal(config SignalConfig) (Signal, error) {
	// A composite payload at the JSON nesting limit may not fit in the
	// Signal envelope. Decoded signals have already passed that boundary.
	switch jsontext.Value(config.Payload.data).Kind() {
	case jsontext.KindBeginArray, jsontext.KindBeginObject:
		if err := jsonv2.MarshalWrite(io.Discard, &config); err != nil {
			return Signal{}, fmt.Errorf("%w: encode signal: %w", ErrInvalidMessage, err)
		}
	}
	return config.admit()
}

func (s SignalConfig) admit() (Signal, error) {
	if !s.ID.Valid() || !s.Payload.Valid() {
		return Signal{}, fmt.Errorf("%w: a Signal requires an ID and a payload", ErrInvalidMessage)
	}
	receipt := SignalReceipt{ID: s.ID, Wait: s.Wait, PayloadDigest: s.Payload.digest()}
	return Signal{receipt: receipt, payload: s.Payload}, nil
}

func (Signal) message()                  {}
func (s Signal) Valid() bool             { return s.receipt.ID.Valid() }
func (s Signal) ID() SignalID            { return s.receipt.ID }
func (s Signal) Wait() WaitKey           { return s.receipt.Wait }
func (s Signal) Payload() Payload        { return s.payload }
func (s Signal) equal(other Signal) bool { return s.receipt == other.receipt }

func (s *Signal) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if !s.Valid() {
		return ErrInvalidMessage
	}
	return jsoncodec.Encode(encoder, &SignalConfig{ID: s.ID(), Wait: s.Wait(), Payload: s.payload})
}

func (s *Signal) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	config, err := jsoncodec.Decode[SignalConfig](decoder)
	if err != nil {
		return err
	}
	value, err := config.admit()
	if err == nil {
		*s = value
	}
	return err
}

func (Signal) JSONSchemaModel() any { return SignalConfig{} }

// SignalReceipt identifies an admitted signal after its payload leaves the
// inbox. PayloadDigest covers only the canonical Payload bytes. ID and
// Wait participate directly in equality. An addressed receipt also closes
// its WaitKey for the life of the log.
type SignalReceipt struct {
	ID            SignalID `json:"id"`
	Wait          WaitKey  `json:"wait,omitzero"`
	PayloadDigest Digest   `json:"payload_digest"`
}

func (s SignalReceipt) confirm(signal Signal) error {
	if signal.receipt != s {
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

func (s signalReceipts) confirmAnswer(wait WaitKey, digest Digest) (bool, error) {
	id, answered := s.byWait[wait]
	if !answered {
		return false, nil
	}
	if s.byID[id].PayloadDigest != digest {
		return false, ErrSignalConflict
	}
	return true, nil
}

// An exact retry is acknowledged without appending. A second committed
// record for the same ID or wait is therefore invalid regardless of payload.
func (s signalReceipts) admit(signal Signal) error {
	if _, exists := s.byID[signal.ID()]; exists || s.answered(signal.Wait()) {
		return ErrSignalConflict
	}
	return nil
}

func (s *signalReceipts) add(receipt SignalReceipt, sizeHint int) {
	if s.byID == nil {
		s.byID = make(map[SignalID]SignalReceipt, sizeHint)
	}
	s.byID[receipt.ID] = receipt
	if receipt.Wait.Valid() {
		if s.byWait == nil {
			s.byWait = make(map[WaitKey]SignalID)
		}
		s.byWait[receipt.Wait] = receipt.ID
	}
}

// A queued signal carries its own receipt. A checkpoint needs separate
// receipts only for signals that have already left the inbox.
func (s signalReceipts) prior(inbox Inbox) []SignalReceipt {
	if len(s.byID) == 0 {
		return nil
	}
	n := inbox.signalCount()
	if n == len(s.byID) {
		return nil
	}
	queued := make(map[SignalID]struct{}, n)
	for signal := range inbox.signals {
		queued[signal.ID()] = struct{}{}
	}
	prior := make([]SignalReceipt, 0, len(s.byID)-n)
	for id, receipt := range s.byID {
		if _, exists := queued[id]; !exists {
			prior = append(prior, receipt)
		}
	}
	slices.SortFunc(prior, func(a, b SignalReceipt) int { return strings.Compare(a.ID.String(), b.ID.String()) })
	return prior
}

func (s *signalReceipts) restore(prior []SignalReceipt, inbox Inbox) {
	n := len(prior) + inbox.signalCount()
	for _, receipt := range prior {
		s.add(receipt, n)
	}
	for signal := range inbox.signals {
		s.add(signal.receipt, n)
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

// StartRejection reports that Child was never started, so it has no Exit. Its
// Failure keeps the classification of the authority or bound that refused it,
// such as [ErrCapabilityDenied] or [ErrResourceLimitExceeded].
type StartRejection struct {
	Child   ProcessID `json:"child"`
	Failure Failure   `json:"failure"`
}

func (StartRejection) message()      {}
func (s StartRejection) Valid() bool { return s.Child.Valid() && s.Failure.Valid() }

// Message has value receivers, so pointers also satisfy the interface.
// Only the value forms can be delivered or retained in an inbox.
func validMessage(message Message) bool {
	switch value := message.(type) {
	case Signal:
		return value.Valid()
	case Completion:
		return value.Valid()
	case Exit:
		return value.Valid()
	case StartRejection:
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

func (i Inbox) conform(conformSignal func(Signal) (Signal, error)) (Inbox, error) {
	conformed := i
	for index, message := range i.All {
		if signal, ok := message.(Signal); ok {
			checked, err := conformSignal(signal)
			if err != nil {
				return Inbox{}, err
			}
			conformed.retainCheck(i, index, checked)
		}
	}
	return conformed, nil
}

// A decoded or borrowed checkpoint can be inspected and recovered in
// parallel. Detach the message slice only on the first new schema proof.
func (i *Inbox) retainCheck(original Inbox, index int, checked Signal) {
	if original.messages[index].(Signal).payload.checked == checked.payload.checked {
		return
	}
	if i.shares(original) {
		i.messages = slices.Clone(original.messages)
	}
	i.messages[index] = checked
}

func (i Inbox) shares(other Inbox) bool {
	return len(i.messages) == len(other.messages) && (len(i.messages) == 0 || &i.messages[0] == &other.messages[0])
}

func (i Inbox) prefix(count int) Inbox {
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

func (i Inbox) signals(yield func(Signal) bool) {
	for _, message := range i.messages {
		if signal, ok := message.(Signal); ok && !yield(signal) {
			return
		}
	}
}

func (i Inbox) signalCount() int {
	count := 0
	for range i.signals {
		count++
	}
	return count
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
		case StartRejection:
			wire[index].StartRejection = &value
		}
	}
	return jsoncodec.Encode(encoder, &wire)
}

func (i *Inbox) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[[]messageWire](decoder)
	if err != nil {
		return err
	}
	value := make([]Message, len(wire))
	for index, item := range wire {
		if !jsonwire.ExactlyOne(item.Signal != nil, item.Completion != nil, item.Exit != nil, item.StartRejection != nil) {
			return fmt.Errorf("%w: exactly one message variant is required", ErrInvalidMessage)
		}
		switch {
		case item.Signal != nil:
			value[index] = *item.Signal
		case item.Completion != nil:
			value[index] = *item.Completion
		case item.Exit != nil:
			value[index] = *item.Exit
		default:
			value[index] = *item.StartRejection
		}
		if !validMessage(value[index]) {
			return ErrInvalidMessage
		}
	}
	*i = Inbox{messages: value}
	return nil
}

type messageWire struct {
	Signal         *Signal         `json:"signal,omitzero"`
	Completion     *Completion     `json:"completion,omitzero"`
	Exit           *Exit           `json:"exit,omitzero"`
	StartRejection *StartRejection `json:"start_rejection,omitzero"`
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
		if !claim(ids, signal.ID()) || signal.Wait().Valid() && !claim(waits, signal.Wait()) {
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
		if receipt, exists := receipts.byID[signal.ID()]; exists {
			if err := receipt.confirm(signal); err != nil {
				return nil, err
			}
		} else {
			fresh = append(fresh, signal)
		}
	}
	return fresh, nil
}
