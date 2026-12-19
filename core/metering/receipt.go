// Package metering carries evidence for auxiliary calls across one execution
// boundary. A missing token count is distinct from a reported zero.
package metering

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/chat"
	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/internal/wirejson"
)

type Source string

const (
	Generation Source = "generation"
	Summary    Source = "summary"
	Decision   Source = "decision"
	Retrieval  Source = "retrieval"
	ToolSearch Source = "tool_search"
	Embedding  Source = "embedding"
)

const maxIDBytes = 512

// Receipt identifies one underlying call. Reusing the same provider-assigned
// identity lets multiple projections refer to a single chargeable invocation.
// All fields are values, so repeated observations can be compared directly.
type Receipt struct {
	ID     string `json:"id"`
	Source Source `json:"source"`
	Model  string `json:"model,omitzero"`
	Counts Counts `json:"counts,omitzero"`
}

var ErrInvalidReceipt = errors.New("metering: invalid receipt")

func (r Receipt) Validate() error {
	if len(r.ID) > maxIDBytes || r.ID == "" || strings.TrimSpace(r.ID) != r.ID || !utf8.ValidString(r.ID) || !utf8.ValidString(r.Model) {
		return fmt.Errorf("%w: invalid identity", ErrInvalidReceipt)
	}
	switch r.Source {
	case Generation, Summary, Decision, Retrieval, ToolSearch, Embedding:
	default:
		return fmt.Errorf("%w: invalid source %q", ErrInvalidReceipt, r.Source)
	}
	if err := r.Counts.validate(); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidReceipt, err)
	}
	return nil
}

func (r *Receipt) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := r.Validate(); err != nil {
		return err
	}
	return wirejson.Encode(encoder, (*wireReceipt)(r))
}

// An outer decoder must not reinterpret the recorded measurements.
var receiptDecoding = jsonv2.JoinOptions(jsonv2.DefaultOptionsV2(), jsonv2.RejectUnknownMembers(true), jsonv2.WithUnmarshalers(nil))

func (r *Receipt) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	var candidate wireReceipt
	if err := jsonv2.UnmarshalDecode(decoder, &candidate, receiptDecoding); err != nil {
		return fmt.Errorf("%w: decode receipt: %w", ErrInvalidReceipt, err)
	}
	if err := (*Receipt)(&candidate).Validate(); err != nil {
		return err
	}
	*r = Receipt(candidate)
	return nil
}

type wireReceipt Receipt

func (Receipt) JSONSchemaModel() any { return wireReceipt{} }

func chatReceipt(source Source, response *chat.Response) (Receipt, string) {
	r := Receipt{Source: source}
	if response == nil || response.Metadata == nil {
		return r, ""
	}
	meta := response.Metadata
	r.Model = meta.Model
	if u := meta.Usage; u != nil {
		r.Counts = Counts{
			Input:      Reported(u.InputTokens),
			Output:     Reported(u.OutputTokens),
			Reasoning:  optional(u.ReasoningTokens),
			CacheRead:  optional(u.CacheReadInputTokens),
			CacheWrite: optional(u.CacheWriteInputTokens),
		}
	}
	return r, meta.ID
}

// Chat derives a receipt from a completed or partially observed model call.
// Use a namespace identifying the provider binding when it supplies IDs.
func Chat(source Source, binding string, response *chat.Response) Receipt {
	r, id := chatReceipt(source, response)
	r.ID = providerIdentity(binding, id)
	return r
}

// GenerationReceipt uses the logical call identity across investigation and
// recovery, even when no provider response or usage was returned.
func GenerationReceipt(call string, response *chat.Response) Receipt {
	r, _ := chatReceipt(Generation, response)
	if call != "" {
		r.ID = identity("", call)
	}
	return r
}

// DecisionCall preserves either reported dimension even if the other is missing.
func DecisionCall(binding string, response *coredecision.Response) Receipt {
	r := Receipt{Source: Decision}
	var id string
	if response != nil && response.Metadata != nil {
		metadata := response.Metadata
		r.Model = metadata.Model
		id = metadata.ID
		if u := metadata.Usage; u != nil {
			r.Counts = Counts{Input: optional(u.InputTokens), Output: optional(u.OutputTokens)}
		}
	}
	r.ID = providerIdentity(binding, id)
	return r
}

func providerIdentity(binding, id string) string {
	// An unscoped provider ID cannot identify one invocation across bindings.
	// Reserve the empty namespace for logical generation calls.
	if binding == "" || id == "" {
		return rand.Text()
	}
	return identity(binding, id)
}

// Frame the two strings before hashing. Provider IDs and process paths
// can both exceed the receipt bound, so consume them with bounded storage.
func identity(namespace, id string) string {
	h := sha256.New()
	var block [1024]byte
	binary.BigEndian.PutUint64(block[:], uint64(len(namespace)))
	h.Write(block[:8])
	for _, part := range [...]string{namespace, id} {
		for len(part) > 0 {
			n := copy(block[:], part)
			h.Write(block[:n])
			part = part[n:]
		}
	}
	var digest [sha256.Size]byte
	return string(hex.AppendEncode(block[:0], h.Sum(digest[:0])))
}
