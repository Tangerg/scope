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

// Transcript is an immutable, non-empty sequence of messages in canonical JSON.
// Its digest ignores key order and white space, but not how a number or a tool
// argument is written.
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

// JSON returns the messages as a canonical JSON array.
func (t Transcript) JSON() string { return string(t.data) }

// Messages returns a copy of the messages.
func (t Transcript) Messages() ([]chat.Message, error) {
	return readMessages(t.data)
}

// DecodeMessages decodes the JSON of a [Transcript] and validates the messages
// like [NewBatch].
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

func canonicalWire(value any) (json.RawMessage, error) {
	return jsonv2.Marshal(value, jsonv2.Deterministic(true), jsontext.ReorderRawObjects(true))
}
