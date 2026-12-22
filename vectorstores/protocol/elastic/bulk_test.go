package elastic

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

func TestBulkReceiptSurvivesReadAndCloseFailures(t *testing.T) {
	closeErr := errors.New("close failed")
	callErr := errors.New("transport failed after receipt")
	const accepted = `{"index":{"_index":"documents","_id":"one","status":201}}`
	const second = `{"index":{"_index":"documents","_id":"two","status":201}}`
	for _, sample := range []struct {
		name    string
		reply   wireReply
		ack     []string
		unknown []string
	}{
		{name: "complete close", reply: wireReply{status: 200, body: `{"errors":false,"items":[` + accepted + `,` + second + `]}`, closeErr: closeErr}, ack: []string{"one", "two"}},
		{name: "complete read", reply: wireReply{status: 200, body: `{"errors":false,"items":[` + accepted + `,` + second + `]}`, readErr: io.ErrUnexpectedEOF}, ack: []string{"one", "two"}},
		{name: "response with call error", reply: wireReply{status: 200, body: `{"errors":false,"items":[` + accepted + `,` + second + `]}`, callErr: callErr}, ack: []string{"one", "two"}},
		{name: "truncated second item", reply: wireReply{status: 200, body: `{"errors":false,"items":[` + accepted + `,{"index":{"_index":"documents","_id":"two","status":201`, readErr: io.ErrUnexpectedEOF}, ack: []string{"one"}, unknown: []string{"two"}},
		{name: "contradictory summary", reply: wireReply{status: 200, body: `{"errors":true,"items":[` + accepted + `,` + second + `]}`, closeErr: closeErr}, unknown: []string{"one", "two"}},
		{name: "conflicting repeated summary", reply: wireReply{status: 200, body: `{"errors":false,"items":[` + accepted + `,` + second + `],"errors":true}`, closeErr: closeErr}, unknown: []string{"one", "two"}},
		{name: "missing HTTP envelope", reply: wireReply{body: `{"errors":false,"items":[` + accepted + `,` + second + `]}`, callErr: callErr}, unknown: []string{"one", "two"}},
		{name: "failed HTTP envelope", reply: wireReply{status: 503, body: `{"errors":false,"items":[` + accepted + `,` + second + `]}`, closeErr: closeErr}, unknown: []string{"one", "two"}},
	} {
		t.Run(sample.name, func(t *testing.T) {
			transport := &scriptedTransport{t: t, replies: []wireReply{sample.reply}}
			err := publishRecords(t, protocolStore(transport, 0), "one", "two")
			writeErr, ok := errors.AsType[*vectorstore.WriteError](err)
			if !ok {
				t.Fatalf("missing write evidence: %v", err)
			}
			outcome := writeErr.Outcome()
			if !slices.Equal(outcome.Acknowledged, sample.ack) || !slices.Equal(outcome.Unconfirmed, sample.unknown) {
				t.Fatalf("outcome=%+v", outcome)
			}
			for _, cause := range []error{sample.reply.readErr, sample.reply.closeErr, sample.reply.callErr} {
				if cause != nil && !errors.Is(err, cause) {
					t.Fatalf("lost %v: %v", cause, err)
				}
			}
			if !transport.bodies[0].closed {
				t.Fatal("receipt body leaked")
			}
		})
	}
}

func TestBulkPublicationPartitionsAndPreservesSegmentEvidence(t *testing.T) {
	const receipt = `{"errors":false,"items":[{"index":{"_index":"documents","_id":"one","status":201}}]}`
	transport := &scriptedTransport{t: t, replies: []wireReply{{status: 200, body: receipt}, {status: 200, body: `{`}}}
	store := protocolStore(transport, 0)
	store.config.MaxBulkBytes = 110
	err := publishRecords(t, store, "one", "two", "three")
	writeErr, ok := errors.AsType[*vectorstore.WriteError](err)
	if !ok {
		t.Fatalf("missing receipt: %v", err)
	}
	outcome := writeErr.Outcome()
	if !slices.Equal(outcome.Acknowledged, []string{"one"}) || !slices.Equal(outcome.Unconfirmed, []string{"two"}) || !slices.Equal(outcome.Unattempted, []string{"three"}) {
		t.Fatalf("segment evidence=%+v", outcome)
	}
	if len(transport.requests) != 2 || transport.requests[0].body != `{"index":{"_index":"documents","_id":"one"}}`+"\n"+`{"content":"one","embedding":[1],"metadata_json":"null"}`+"\n" {
		t.Fatalf("publications=%+v", transport.requests)
	}
	if transport.requests[0].header.Get("Content-Type") != "application/x-ndjson" {
		t.Fatal("bulk framing media type changed")
	}
}

func TestDeletePlanOwnsVersionAndAbsenceSemantics(t *testing.T) {
	const missing = `{"errors":false,"items":[{"delete":{"_index":"documents","_id":"one","status":404}}]}`
	t.Run("unconditional", func(t *testing.T) {
		transport := &scriptedTransport{t: t, replies: []wireReply{{status: http.StatusOK, body: missing}}}
		if err := protocolStore(transport, 0).DeleteIDs(t.Context(), []string{"one"}); err != nil {
			t.Fatal(err)
		}
		if want := `{"delete":{"_index":"documents","_id":"one"}}` + "\n"; transport.requests[0].body != want {
			t.Fatalf("body = %s", transport.requests[0].body)
		}
	})
	t.Run("conditional", func(t *testing.T) {
		transport := &scriptedTransport{t: t, replies: []wireReply{
			{status: http.StatusOK, body: scrollPage("cursor", 1, scrollHit("one", "alpha"))},
			{status: http.StatusOK, body: `{"succeeded":true,"num_freed":1}`},
			{status: http.StatusOK, body: missing},
		}}
		if err := protocolStore(transport, 0).DeleteMatching(t.Context(), filter.EQ("tenant", "alpha"), fixtureBudget()); err == nil {
			t.Fatal("a vanished snapshot member was reported as deleted")
		}
		if body := transport.requests[2].body; !strings.Contains(body, `"if_seq_no":3,"if_primary_term":1`) {
			t.Fatalf("conditional version was lost: %s", body)
		}
	})
}

func TestBulkPlanRejectsInvalidAdmissionWithoutPublication(t *testing.T) {
	transport := &scriptedTransport{t: t}
	store := protocolStore(transport, 0)
	store.config.MaxBulkBytes = 110
	if err := publishRecords(t, store, "one", strings.Repeat("x", 80)); err == nil || !strings.Contains(err.Error(), "MaxBulkBytes is 110") {
		t.Fatalf("oversized action admitted: %v", err)
	}
	if err := publishRecords(t, store, strings.Repeat("x", 513)); !errors.Is(err, vectorstore.ErrInvalidDocument) {
		t.Fatalf("oversized identity admitted: %v", err)
	}
}

func TestBulkResponseLimitKeepsCompleteItemPrefix(t *testing.T) {
	const prefix = `{"errors":false,"items":[{"index":{"_index":"documents","_id":"one","status":201}},`
	const suffix = `{"index":{"_index":"documents","_id":"two","status":201}}]}`
	transport := &scriptedTransport{t: t, replies: []wireReply{{status: http.StatusOK, body: prefix + suffix}}}
	err := publishRecords(t, protocolStore(transport, int64(len(prefix))), "one", "two")
	writeErr, ok := errors.AsType[*vectorstore.WriteError](err)
	_, limited := errors.AsType[*http.MaxBytesError](err)
	if !ok || !limited || !slices.Equal(writeErr.Outcome().Acknowledged, []string{"one"}) || !slices.Equal(writeErr.Outcome().Unconfirmed, []string{"two"}) {
		t.Fatalf("bounded receipt: %v", err)
	}
}

func publishRecords(t *testing.T, store *Store, ids ...string) error {
	t.Helper()
	plan := store.plan(operationIndex)
	for _, id := range ids {
		if err := plan.add(id, nil, &StoredDocument{Content: id, Embedding: []float32{1}, MetadataJSON: "null"}); err != nil {
			return err
		}
	}
	return plan.publish(t.Context(), store.client)
}
