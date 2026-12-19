package session

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
)

// Transcript freezes one nonempty append. The canonical JSON owns the messages.
// Its digest ignores object key order and insignificant whitespace, preserving
// number spellings and the model's exact tool argument strings.
type Transcript struct {
	data   json.RawMessage
	digest string
	count  int
}

func freezeTranscript(messages []chat.Message) (Transcript, error) {
	encoded, err := canonicalWire(messages)
	if err != nil {
		return Transcript{}, fmt.Errorf("%w: encode messages: %w", ErrInvalidBatch, err)
	}
	if err := historyMessages(messages).validateBatch(); err != nil {
		return Transcript{}, err
	}
	sum := sha256.Sum256(encoded)
	return Transcript{data: encoded, digest: hex.EncodeToString(sum[:]), count: len(messages)}, nil
}

func (t Transcript) Digest() string { return t.digest }
func (t Transcript) Len() int       { return t.count }

// JSON returns the canonical array for storage.
func (t Transcript) JSON() string { return string(t.data) }

// Messages returns an independent projection of the canonical array.
func (t Transcript) Messages() ([]chat.Message, error) {
	return readMessages(t.data)
}

// DecodeMessages admits a stored array of messages as one complete append.
func DecodeMessages(data []byte) ([]chat.Message, error) {
	messages, err := readMessages(data)
	if err != nil {
		return nil, err
	}
	if err := historyMessages(messages).validateBatch(); err != nil {
		return nil, err
	}
	return messages, nil
}

func readMessages(data []byte) ([]chat.Message, error) {
	var messages []chat.Message
	if err := jsonv2.Unmarshal(data, &messages, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("%w: decode messages: %w", ErrInvalidBatch, err)
	}
	return messages, nil
}

// Retry identity ignores object order, including inside raw provider values.
// Number spellings and strings, such as tool arguments, remain exact.
func canonicalWire(value any) (json.RawMessage, error) {
	encoded, err := jsonv2.Marshal(value)
	if err != nil {
		return nil, err
	}
	wire := jsontext.Value(encoded)
	if err := wire.Format(jsontext.ReorderRawObjects(true)); err != nil {
		return nil, err
	}
	return json.RawMessage(wire), nil
}
