package metering_test

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/metering"
)

func TestBoundReceiptsPreserveIdentityWithoutCopyingProviderIDs(t *testing.T) {
	binding := strings.Repeat("a", 2051)
	provider := strings.Repeat("界", 1024)
	message := chat.NewAssistantMessage(chat.NewTextPart("one"))
	response := &chat.Response{
		Output:   &chat.Output{Message: &message, FinishReason: chat.FinishReasonStop},
		Metadata: &chat.ResponseMetadata{ID: provider, Model: "model", Usage: &chat.Usage{InputTokens: 9, CacheReadInputTokens: new(int64(3))}},
	}
	if err := response.Validate(); err != nil {
		t.Fatal(err)
	}
	r := metering.Chat(metering.Summary, binding, response)
	if err := r.Validate(); err != nil || len(r.ID) > 512 || r != metering.Chat(metering.Summary, binding, response) {
		t.Fatalf("invalid or unstable receipt %v: %v", r, err)
	}
	if got := metering.DecisionCall(binding, &decision.Response{Metadata: &decision.ResponseMetadata{ID: provider}}); got.ID != r.ID {
		t.Fatal("provider identity depends on the projection")
	}
	*response.Metadata.Usage.CacheReadInputTokens = 0
	if r.Counts.CacheRead != metering.Reported(3) {
		t.Fatal("response mutated the receipt")
	}
	response.Metadata.ID = "a" + provider
	if shifted := metering.Chat(metering.Summary, binding[1:], response); shifted.ID == r.ID {
		t.Fatal("ambiguous binding and provider tuple")
	}
	response.Metadata.ID = provider + "b"
	if extended := metering.Chat(metering.Summary, binding, response); extended.ID == r.ID {
		t.Fatal("provider identity was truncated")
	}
	a, b := metering.Chat(metering.Generation, "", response), metering.Chat(metering.Generation, "", response)
	if a.ID == b.ID || a.ID == "" || b.ID == "" {
		t.Fatal("unbound provider identities merged two distinct calls")
	}
}

func TestReceiptWireDistinguishesUnknownPartialAndReportedZero(t *testing.T) {
	for _, test := range []struct {
		name     string
		counts   metering.Counts
		subtotal int64
		complete bool
		wire     string
	}{
		{name: "absent", wire: `{"id":"r","source":"decision"}`},
		{name: "input only", counts: metering.Counts{Input: metering.Reported(0)}, wire: `{"id":"r","source":"decision","counts":{"input_tokens":0}}`},
		{name: "output only", counts: metering.Counts{Output: metering.Reported(7)}, subtotal: 7, wire: `{"id":"r","source":"decision","counts":{"output_tokens":7}}`},
		{name: "known zero", counts: metering.Counts{Input: metering.Reported(0), Output: metering.Reported(0)}, complete: true, wire: `{"id":"r","source":"decision","counts":{"input_tokens":0,"output_tokens":0}}`},
		{name: "maximum", counts: metering.Counts{Input: metering.Reported(math.MaxInt64), Output: metering.Reported(0)}, subtotal: math.MaxInt64, complete: true, wire: `{"id":"r","source":"decision","counts":{"input_tokens":9223372036854775807,"output_tokens":0}}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			r := metering.Receipt{ID: "r", Source: metering.Decision, Counts: test.counts}
			data, err := jsonv2.Marshal(r)
			if err != nil || string(data) != test.wire {
				t.Fatalf("wire %s, %v", data, err)
			}
			got := metering.Receipt{Counts: metering.Counts{Output: metering.Reported(3)}}
			if err := jsonv2.Unmarshal(data, &got); err != nil || got != r {
				t.Fatalf("decoded %+v, %v", got, err)
			}
			if subtotal, complete := got.Counts.Total(); subtotal != test.subtotal || complete != test.complete {
				t.Fatalf("total=(%d,%t)", subtotal, complete)
			}
		})
	}
}

func TestReceiptRejectsConflictingOrUnrepresentableEvidenceAtomically(t *testing.T) {
	initial := metering.Receipt{ID: "previous", Source: metering.Retrieval}
	for _, fields := range []string{
		`"tokens":{}`, `"input_unknown":true`, `"output_unknown":false`,
		`"counts":{"input_tokens":1.0}`, `"counts":{"input_tokens":"1"}`, `"counts":{"input_tokens":-1}`,
		`"counts":{"input_tokens":9223372036854775808}`,
		`"counts":{"input_tokens":9223372036854775807,"output_tokens":1}`,
		`"counts":{"cache_read_input_tokens":0}`,
		`"counts":{"input_tokens":5,"cache_read_input_tokens":4,"cache_write_input_tokens":2}`,
		`"counts":{"output_tokens":3,"reasoning_tokens":4}`,
	} {
		got := initial
		data := []byte(`{"id":"next","source":"generation",` + fields + `}`)
		if err := jsonv2.Unmarshal(data, &got); !errors.Is(err, metering.ErrInvalidReceipt) || got != initial {
			t.Fatalf("accepted or partially applied %s: %+v %v", data, got, err)
		}
	}
}

func TestReceiptOwnsNestedCountDecoding(t *testing.T) {
	var receipt metering.Receipt
	override := jsonv2.WithUnmarshalers(jsonv2.UnmarshalFunc(func(_ []byte, c *metering.Count) error { *c = metering.Reported(999); return nil }))
	if err := jsonv2.Unmarshal([]byte(`{"id":"r","source":"decision","counts":{"input_tokens":7}}`), &receipt, override); err != nil || receipt.Counts.Input != metering.Reported(7) {
		t.Fatalf("rewritten receipt: %+v, %v", receipt, err)
	}
	for _, wire := range []string{
		`{"id":"r","id":"r","source":"decision"}`,
		`{"ID":"r","source":"decision"}`,
		"{\"id\":\"a\xffb\",\"source\":\"decision\"}",
	} {
		if err := jsonv2.Unmarshal([]byte(wire), &receipt, jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true), jsonv2.MatchCaseInsensitiveNames(true)); err == nil {
			t.Errorf("accepted %q", wire)
		}
	}
}
