package run

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"iter"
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
	// jsontext limits nesting depth, so a composite payload it accepts may not fit
	// inside the Signal envelope.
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

func (s signalReceipts) prior(inbox Inbox) []SignalReceipt {
	if len(s.byID) == 0 {
		return nil
	}
	n := inbox.receiptCount()
	if n == len(s.byID) {
		return nil
	}
	queued := make(map[SignalID]struct{}, n)
	for receipt := range inbox.receipts {
		queued[receipt.ID] = struct{}{}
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
	n := len(prior) + inbox.receiptCount()
	for _, receipt := range prior {
		s.add(receipt, n)
	}
	for receipt := range inbox.receipts {
		s.add(receipt, n)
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

// Inbox is an immutable delivery. Its Messages answer what the process awaits, and
// one Step receives and consumes them. A Signal without a wait answers nothing: it
// stays queued, visible to every Step, until one consumes it with
// [Transition.ConsumeSignals].
type Inbox struct {
	messages []Message
	signals  []Signal
}

// NewInbox admits message values in delivery order for a host-constructed Turn.
func NewInbox(messages ...Message) (Inbox, error) {
	var inbox Inbox
	for _, message := range messages {
		if !validMessage(message) {
			return Inbox{}, ErrInvalidMessage
		}
		inbox.add(message)
	}
	return inbox, nil
}

// Messages returns the answers in the order they were committed.
func (i Inbox) Messages() []Message { return slices.Clone(i.messages) }

// Signals visits the queued Signals that name no wait, in admission order.
func (i Inbox) Signals() iter.Seq[Signal] { return slices.Values(i.signals) }

func (i Inbox) empty() bool { return len(i.messages) == 0 && len(i.signals) == 0 }

func (i *Inbox) add(message Message) {
	if signal, ok := message.(Signal); ok && !signal.Wait().Valid() {
		i.signals = append(i.signals, signal)
		return
	}
	i.messages = append(i.messages, message)
}

func (i Inbox) prefix(messages, signals int) Inbox {
	return Inbox{messages: prefix(i.messages, messages), signals: prefix(i.signals, signals)}
}

func prefix[T any](queue []T, count int) []T {
	if count == 0 {
		return nil
	}
	return queue[:count:count]
}

func (i Inbox) clone() Inbox {
	return Inbox{messages: slices.Clone(i.messages), signals: slices.Clone(i.signals)}
}

func (i Inbox) split(step Stepped) (consumed, left Inbox, err error) {
	if step.Messages > len(i.messages) || step.Signals > len(i.signals) {
		return Inbox{}, Inbox{}, fmt.Errorf("%w: the Step was given more than its process received", ErrInvalidTransition)
	}
	consumed.messages, left.messages = prefix(i.messages, step.Messages), i.messages[step.Messages:]
	named, visited := step.Transition.consumedSignals, 0
	var skipped []Signal
	for ; len(named) != 0 && visited < step.Signals; visited++ {
		if signal := i.signals[visited]; signal.ID() == named[0] {
			consumed.signals, named = append(consumed.signals, signal), named[1:]
		} else {
			skipped = append(skipped, signal)
		}
	}
	if len(named) != 0 {
		return Inbox{}, Inbox{}, fmt.Errorf("%w: signal %q was not delivered or is named out of order", ErrInvalidTransition, named[0])
	}
	left.signals = i.signals[visited:]
	if len(skipped) != 0 {
		left.signals = slices.Concat(skipped, left.signals)
	}
	return consumed, left, nil
}

func (i Inbox) conform(conformSignal func(Signal) (Signal, error)) (Inbox, error) {
	messages, err := conformSignals(i.messages, conformSignal)
	if err != nil {
		return Inbox{}, err
	}
	signals, err := conformSignals(i.signals, conformSignal)
	if err != nil {
		return Inbox{}, err
	}
	return Inbox{messages: messages, signals: signals}, nil
}

func conformSignals[M Message](queue []M, conformSignal func(Signal) (Signal, error)) ([]M, error) {
	conformed := queue
	for index, message := range queue {
		signal, ok := Message(message).(Signal)
		if !ok {
			continue
		}
		checked, err := conformSignal(signal)
		if err != nil {
			return nil, err
		}
		if checked.payload.checked == signal.payload.checked {
			continue
		}
		if shares(conformed, queue) {
			conformed = slices.Clone(queue)
		}
		conformed[index] = Message(checked).(M)
	}
	return conformed, nil
}

func (i Inbox) shares(other Inbox) bool {
	return shares(i.messages, other.messages) && shares(i.signals, other.signals)
}

func shares[M Message](queue, other []M) bool {
	return len(queue) == len(other) && (len(queue) == 0 || &queue[0] == &other[0])
}

func (i Inbox) receipts(yield func(SignalReceipt) bool) {
	for _, message := range i.messages {
		if signal, ok := message.(Signal); ok && !yield(signal.receipt) {
			return
		}
	}
	for _, signal := range i.signals {
		if !yield(signal.receipt) {
			return
		}
	}
}

func (i Inbox) receiptCount() int {
	count := 0
	for range i.receipts {
		count++
	}
	return count
}

func (i *Inbox) MarshalJSONTo(encoder *jsontext.Encoder) error {
	wire := make([]messageWire, 0, len(i.messages)+len(i.signals))
	for _, message := range i.messages {
		switch value := message.(type) {
		case Signal:
			wire = append(wire, messageWire{Signal: &value})
		case Completion:
			wire = append(wire, messageWire{Completion: &value})
		case Exit:
			wire = append(wire, messageWire{Exit: &value})
		case StartRejection:
			wire = append(wire, messageWire{StartRejection: &value})
		}
	}
	for index := range i.signals {
		wire = append(wire, messageWire{Signal: &i.signals[index]})
	}
	return jsoncodec.Encode(encoder, &wire)
}

func (i *Inbox) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	wire, err := jsoncodec.Decode[[]messageWire](decoder)
	if err != nil {
		return err
	}
	messages := make([]Message, len(wire))
	for index, item := range wire {
		if !jsonwire.ExactlyOne(item.Signal != nil, item.Completion != nil, item.Exit != nil, item.StartRejection != nil) {
			return fmt.Errorf("%w: exactly one message variant is required", ErrInvalidMessage)
		}
		switch {
		case item.Signal != nil:
			messages[index] = *item.Signal
		case item.Completion != nil:
			messages[index] = *item.Completion
		case item.Exit != nil:
			messages[index] = *item.Exit
		default:
			messages[index] = *item.StartRejection
		}
	}
	inbox, err := NewInbox(messages...)
	if err == nil {
		*i = inbox
	}
	return err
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
