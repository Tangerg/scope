// Package metering collects the token usage of model calls that run inside
// another operation, such as a tool that asks a model.
package metering

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/chat"
	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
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

func (Source) JSONSchemaEnum() []string {
	return []string{string(Generation), string(Summary), string(Decision), string(Retrieval), string(ToolSearch), string(Embedding)}
}

const (
	maxIDBytes          = 512
	generationNamespace = ""
)

// Receipt is the usage of one model call. Receipts with the same ID describe
// the same call, which is charged once.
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
	if !slices.Contains(r.Source.JSONSchemaEnum(), string(r.Source)) {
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
	return jsoncodec.Encode(encoder, (*wireReceipt)(r))
}

func (r *Receipt) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	return jsoncodec.Admit(decoder, (*wireReceipt)(r), ErrInvalidReceipt, "receipt", func(candidate *wireReceipt) error { return (*Receipt)(candidate).Validate() })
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

// Chat derives the receipt of a chat call. binding identifies the configured
// provider, within which response IDs are unique.
func Chat(source Source, binding string, response *chat.Response) Receipt {
	r, id := chatReceipt(source, response)
	r.ID = providerIdentity(binding, id)
	return r
}

// GenerationReceipt identifies the receipt by the caller's own name for the
// call, which exists even when the provider returned no response.
func GenerationReceipt(call string, response *chat.Response) Receipt {
	r, _ := chatReceipt(Generation, response)
	if call != "" {
		r.ID = identity(generationNamespace, call)
	}
	return r
}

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
	if binding == generationNamespace || id == "" {
		return rand.Text()
	}
	return identity(binding, id)
}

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
