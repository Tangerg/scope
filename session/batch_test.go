package session_test

import (
	"crypto/rand"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/session"
)

func TestBatchAdmitsOnlyCompleteIdentifiedAppends(t *testing.T) {
	message := chat.NewUserMessage(chat.NewTextPart("question"))
	id, identifierErr := session.NewAppendID("append")
	if identifierErr != nil || id.String() != "append" {
		t.Fatal(id, identifierErr)
	}
	for _, id := range []string{"", " leading", "trailing ", "line\nbreak", string([]byte{0xff})} {
		if _, err := session.NewAppendID(id); !errors.Is(err, session.ErrInvalidAppendID) {
			t.Errorf("NewAppendID(%q) = %v", id, err)
		}
	}
	for _, test := range []struct {
		name         string
		conversation session.ConversationID
		id           session.AppendID
		messages     []chat.Message
	}{
		{"conversation", "", "append", []chat.Message{message}},
		{"append identity", "conversation", "", []chat.Message{message}},
		{"empty", "conversation", "append", nil},
		{"invalid message", "conversation", "append", []chat.Message{{}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := session.NewBatch(test.conversation, test.id, test.messages...); !errors.Is(err, session.ErrInvalidBatch) {
				t.Fatal(err)
			}
		})
	}
	if err := (session.Batch{}).Validate(); !errors.Is(err, session.ErrInvalidBatch) {
		t.Fatal(err)
	}
	if messages, err := (session.Transcript{}).Messages(); messages != nil || !errors.Is(err, session.ErrInvalidBatch) {
		t.Fatalf("empty transcript produced %v, %v", messages, err)
	}
	if _, err := jsonv2.Marshal(session.Batch{}); !errors.Is(err, session.ErrInvalidBatch) {
		t.Fatal(err)
	}
}

func TestBatchCanonicalizesRawObjectsWithoutRoundingNumbers(t *testing.T) {
	left := chat.NewUserMessage(chat.NewTextPart("question"))
	left.Metadata = modeltest.Metadata(t, map[string]json.RawMessage{"nested": json.RawMessage(` { "z": 9007199254740993, "a": {"d": 4, "c": 3} } `)})
	right := left.Clone()
	if setErr := right.Metadata.Set("nested", json.RawMessage(`{"a":{"c":3,"d":4},"z":9007199254740993}`)); setErr != nil {
		t.Fatal(setErr)
	}
	first := mustBatch(t, "conversation", "append", left)
	second := mustBatch(t, "conversation", "append", right)
	if first.Receipt().Digest != second.Receipt().Digest || first.Transcript().JSON() != second.Transcript().JSON() {
		t.Fatalf("equivalent object representations conflict:\n%s\n%s", first.Transcript().JSON(), second.Transcript().JSON())
	}
	// A field reorder would change receipts that outlive the current binary.
	const stored = `[{"role":"user","parts":[{"kind":"text","text":"question"}],"metadata":{"nested":{"a":{"c":3,"d":4},"z":9007199254740993}}}]`
	if got := first.Transcript().JSON(); got != stored {
		t.Fatalf("stored transcript changed: %s", got)
	}
	wire, err := jsonv2.Marshal(first, jsontext.CanonicalizeRawInts(true))
	if err != nil {
		t.Fatal(err)
	}
	var retry session.Batch
	if err := jsonv2.Unmarshal(wire, &retry); err != nil || retry.Receipt() != first.Receipt() {
		t.Fatalf("transport changed the append identity: %s, %v", wire, err)
	}
	if !reflect.DeepEqual(batchMessages(t, first), batchMessages(t, second)) {
		t.Fatal("message projections differ from their canonical wire owner")
	}
}

func TestBatchPreservesToolArgumentText(t *testing.T) {
	message := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{
		ID: "call", Name: "lookup", Arguments: `{"b":2,"a":1}`,
	}))
	result := chat.NewToolMessage(chat.ToolResult{ID: "call", Name: "lookup", IsError: true, Output: tool.NewTextOutput("invalid arguments")})
	first := mustBatch(t, "conversation", "append", message, result)
	message.Parts[0].ToolCall.Arguments = ` { "a": 1, "b": 2 } `
	second := mustBatch(t, "conversation", "append", message, result)
	if first.Receipt().Digest == second.Receipt().Digest {
		t.Fatal("history discarded the model's distinct argument text")
	}
	message.Parts[0].ToolCall.Arguments = `{"incomplete":`
	malformed := mustBatch(t, "conversation", "malformed", message, result)
	if got := batchMessages(t, malformed)[0].Parts[0].ToolCall.Arguments; got != message.Parts[0].ToolCall.Arguments {
		t.Fatalf("untrusted proposal changed: %q", got)
	}
}

func TestDecodeMessagesAdmitsOnlyCompletePayloads(t *testing.T) {
	batch := mustBatch(t, "conversation", "append", chat.NewUserMessage(chat.NewTextPart("question")))
	raw := batch.Transcript().JSON()
	messages, err := session.DecodeMessages([]byte(raw))
	if err != nil || !reflect.DeepEqual(messages, batchMessages(t, batch)) {
		t.Fatalf("decoded messages = %#v, error = %v", messages, err)
	}
	for _, malformed := range []string{
		``, `null`, `[]`, `{}`, `[{}]`, `[{"role":"unknown","parts":[]}]`,
		`[{"role":"user","parts":[{"kind":"text","text":"question"}],"unknown":true}]`,
		raw + ` []`,
		raw[:len(raw)-1],
	} {
		if decoded, err := session.DecodeMessages([]byte(malformed)); !errors.Is(err, session.ErrInvalidBatch) || decoded != nil {
			t.Fatalf("DecodeMessages(%q) = %#v, %v", malformed, decoded, err)
		}
	}
}

func TestHistoryAdmitsNoSystemMessages(t *testing.T) {
	_, err := session.NewBatch("conversation", "append", chat.NewSystemMessage("instruction"), chat.NewUserMessage(chat.NewTextPart("question")))
	if !errors.Is(err, session.ErrInvalidBatch) || !errors.Is(err, session.ErrSystemMessage) {
		t.Fatalf("NewBatch error = %v, want ErrInvalidBatch and ErrSystemMessage", err)
	}
	stored := `[{"role":"system","parts":[{"kind":"text","text":"instruction"}]}]`
	if _, err := session.DecodeMessages([]byte(stored)); !errors.Is(err, session.ErrSystemMessage) {
		t.Fatalf("DecodeMessages error = %v, want ErrSystemMessage", err)
	}
}

func TestBatchSchemaDescribesItsTypedWire(t *testing.T) {
	schema, err := jsonschema.For[session.Batch]()
	if err != nil {
		t.Fatal(err)
	}
	batch := mustBatch(t, "conversation", "append", chat.NewUserMessage(chat.NewTextPart("question")))
	encoded, err := jsonv2.Marshal(batch)
	if err != nil {
		t.Fatal(err)
	}
	if err := schema.Validate(encoded); err != nil {
		t.Fatalf("schema rejected encoded batch %s: %v", encoded, err)
	}
	for _, malformed := range []string{
		`{"conversation_id":"conversation","id":"append","messages":"encoded"}`,
		`{"conversation_id":"conversation","id":"append","messages":[{"role":"user","parts":"encoded"}]}`,
		`{"conversation_id":"conversation","id":"append","messages":[{"role":"user","parts":[],"unexpected":true}]}`,
	} {
		if err := schema.Validate([]byte(malformed)); !errors.Is(err, jsonschema.ErrValidation) {
			t.Fatalf("schema accepted malformed message shape %s: %v", malformed, err)
		}
	}
}

func TestBatchOwnsItsSnapshotAndSurvivesSerialization(t *testing.T) {
	message := chat.NewUserMessage(chat.NewTextPart("question"))
	message.Metadata = modeltest.Metadata(t, map[string]json.RawMessage{"source": json.RawMessage(`{"name":"original"}`)})
	batch := mustBatch(t, "conversation", "append", message)
	if batch.Transcript().Len() != 1 {
		t.Fatalf("batch length = %d", batch.Transcript().Len())
	}
	want := batchMessages(t, batch)
	digest := batch.Receipt().Digest
	message.Parts[0].Text = "mutated input"
	message.Metadata.Delete("source")
	messages := batchMessages(t, batch)
	messages[0].Parts[0].Text = "mutated projection"
	messages[0].Metadata.Delete("source")
	encoded := batch.Transcript().JSON()
	if batch.Receipt().Digest != digest || !reflect.DeepEqual(batchMessages(t, batch), want) {
		t.Fatal("batch shares mutable caller memory")
	}
	rewrite := jsonv2.MarshalFunc(func(raw json.RawMessage) ([]byte, error) {
		clear(raw)
		return []byte("null"), nil
	})
	wire, err := jsonv2.Marshal(batch, jsonv2.WithMarshalers(rewrite))
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Messages json.RawMessage `json:"messages"`
	}
	if err := jsonv2.Unmarshal(wire, &payload); err != nil {
		t.Fatal(err)
	}
	if string(payload.Messages) != encoded || batch.Transcript().JSON() != encoded {
		t.Fatalf("serialized append changed the canonical messages: %s", payload.Messages)
	}
	var recovered session.Batch
	if err := jsonv2.Unmarshal(wire, &recovered); err != nil {
		t.Fatal(err)
	}
	if recovered.Receipt() != batch.Receipt() || !reflect.DeepEqual(batchMessages(t, recovered), want) {
		t.Fatal("serialized batch lost retry identity or content")
	}
	for _, malformed := range []string{
		`null`, `{}`, `{"conversation_id":"conversation","id":"append","messages":[]}`,
		string(wire[:len(wire)-1]) + `,"digest":"caller-owned"}`,
	} {
		if err := jsonv2.Unmarshal([]byte(malformed), &recovered); !errors.Is(err, session.ErrInvalidBatch) {
			t.Fatalf("invalid wire accepted: %s: %v", malformed, err)
		}
		if recovered.Receipt().Digest != batch.Receipt().Digest {
			t.Fatal("failed admission replaced the prior batch")
		}
	}
}

func TestReceiptConfirmsOnlyItsExactBatch(t *testing.T) {
	batch := mustBatch(t, "conversation", "append", chat.NewUserMessage(chat.NewTextPart("question")))
	receipt := batch.Receipt()
	if err := receipt.ValidateFor(batch); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []session.Receipt{
		{},
		{ConversationID: "another", ID: receipt.ID, Digest: receipt.Digest},
		{ConversationID: receipt.ConversationID, ID: "another", Digest: receipt.Digest},
		{ConversationID: receipt.ConversationID, ID: receipt.ID, Digest: "another"},
	} {
		if err := candidate.ValidateFor(batch); !errors.Is(err, session.ErrInvalidReceipt) {
			t.Fatalf("receipt %+v accepted: %v", candidate, err)
		}
	}
	if err := receipt.ValidateFor(session.Batch{}); !errors.Is(err, session.ErrInvalidReceipt) {
		t.Fatal(err)
	}
}

func batchMessages(t testing.TB, batch session.Batch) []chat.Message {
	t.Helper()
	messages, err := batch.Transcript().Messages()
	if err != nil {
		t.Fatal(err)
	}
	return messages
}

func mustBatch(t testing.TB, conversation session.ConversationID, id session.AppendID, messages ...chat.Message) session.Batch {
	t.Helper()
	batch, err := session.NewBatch(conversation, id, messages...)
	if err != nil {
		t.Fatal(err)
	}
	return batch
}

func appendMessages(t testing.TB, writer session.Writer, conversation session.ConversationID, messages ...chat.Message) (session.Receipt, error) {
	t.Helper()
	return writer.Append(t.Context(), mustBatch(t, conversation, session.AppendID(rand.Text()), messages...))
}

func TestAppendRequiresCompleteToolExchanges(t *testing.T) {
	call := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "a", Name: "read"}))
	result := chat.NewToolMessage(chat.ToolResult{ID: "a", Name: "read"})
	for _, messages := range [][]chat.Message{
		{call}, {result}, {call, call, result}, {call, result, result},
		{call, chat.NewToolMessage(chat.ToolResult{ID: "a", Name: "other"})},
	} {
		wire, err := jsonv2.Marshal(messages)
		if err != nil {
			t.Fatal(err)
		}
		_, createErr := session.NewBatch("c", "b", messages...)
		_, decodeErr := session.DecodeMessages(wire)
		for _, failure := range []error{createErr, decodeErr} {
			if !errors.Is(failure, session.ErrInvalidBatch) || !errors.Is(failure, chat.ErrContextReplay) {
				t.Errorf("incomplete exchange %s: %v", wire, failure)
			}
		}
	}
}
