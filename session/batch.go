package session

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var (
	ErrInvalidAppendID    = errors.New("session: invalid append ID")
	ErrInvalidBatch       = errors.New("session: invalid append batch")
	ErrInvalidReceipt     = errors.New("session: invalid append receipt")
	ErrAppendConflict     = errors.New("session: append ID already names different messages")
	ErrConversationClosed = errors.New("session: conversation is permanently closed")
	// ErrSystemMessage rejects a system message as history: the request owns
	// its current system prefix, so a stored one could only compete with it.
	ErrSystemMessage = errors.New("session: system messages belong to the request, not history")
)

// AppendID names one immutable append within a conversation. A retry must use
// the same ID and the same complete batch, including after acknowledgment loss.
type AppendID string

func NewAppendID(value string) (AppendID, error) {
	id := AppendID(value)
	if err := id.Validate(); err != nil {
		return "", err
	}
	return id, nil
}

func (a AppendID) String() string { return string(a) }

func (a AppendID) Validate() error {
	if err := validateIdentifier(string(a)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidAppendID, err)
	}
	return nil
}

// Batch binds a frozen transcript to a direct append identity. Its zero value
// cannot be written. Managed turns bind their transcripts to turn IDs instead.
type Batch struct {
	conversationID ConversationID
	id             AppendID
	transcript     Transcript
}

func NewBatch(conversationID ConversationID, id AppendID, messages ...chat.Message) (Batch, error) {
	if err := conversationID.Validate(); err != nil {
		return Batch{}, fmt.Errorf("%w: %w", ErrInvalidBatch, err)
	}
	if err := id.Validate(); err != nil {
		return Batch{}, fmt.Errorf("%w: %w", ErrInvalidBatch, err)
	}
	transcript, err := freezeTranscript(messages)
	if err != nil {
		return Batch{}, err
	}
	return Batch{conversationID: conversationID, id: id, transcript: transcript}, nil
}

func (b Batch) Transcript() Transcript { return b.transcript }

// Receipt is the acknowledgment a Writer returns once this batch's atomic
// append is committed.
func (b Batch) Receipt() Receipt {
	return Receipt{ConversationID: b.conversationID, ID: b.id, Digest: b.transcript.Digest()}
}

func (b Batch) Validate() error {
	if b.transcript.Len() == 0 {
		return ErrInvalidBatch
	}
	return nil
}

func (b *Batch) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := b.Validate(); err != nil {
		return err
	}
	wire := batchWire[json.RawMessage]{ConversationID: b.conversationID, ID: b.id, Messages: b.transcript.data}
	return jsoncodec.Encode(encoder, &wire)
}

func (b *Batch) UnmarshalJSON(data []byte) error {
	var wire batchWire[[]chat.Message]
	if err := jsonv2.Unmarshal(data, &wire, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%w: decode batch: %w", ErrInvalidBatch, err)
	}
	batch, err := NewBatch(wire.ConversationID, wire.ID, wire.Messages...)
	if err != nil {
		return err
	}
	*b = batch
	return nil
}

type batchWire[M any] struct {
	ConversationID ConversationID `json:"conversation_id"`
	ID             AppendID       `json:"id"`
	Messages       M              `json:"messages"`
}

func (Batch) JSONSchemaModel() any { return batchWire[[]chat.Message]{} }

// Receipt acknowledges the entire named batch. A zero receipt proves nothing
// about a failed attempt; submitting the same Batch safely resolves that doubt.
// Stores return a receipt only after their atomic append is acknowledged.
type Receipt struct {
	ConversationID ConversationID
	ID             AppendID
	Digest         string
}

func (r Receipt) ValidateFor(batch Batch) error {
	if batch.Validate() != nil || r != batch.Receipt() {
		return ErrInvalidReceipt
	}
	return nil
}
