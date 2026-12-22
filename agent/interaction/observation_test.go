package interaction

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/run"
)

func TestCommittedEvidenceRejectsContradictoryOpaqueOutcomes(t *testing.T) {
	for _, row := range []struct {
		name, wire string
		status     run.SettlementStatus
		model      bool
	}{
		{name: "unknown cannot prove nonexecution", wire: `{"operation":"model_call","diagnostic":"lost","usage_receipts":[{"id":"screen","source":"decision"}],"not_executed":true}`, status: run.SettlementStatusUnknown, model: true},
		{name: "tool error cannot add a final result", wire: `{"operation":"tool_call","diagnostic":"lost","usage_receipts":[{"id":"screen","source":"decision"}],"result":{"id":"call","name":"tool"}}`, status: run.SettlementStatusUnknown},
		{name: "tool error cannot add an input question", wire: `{"operation":"tool_call","diagnostic":"lost","usage_receipts":[{"id":"screen","source":"decision"}],"input_required":true}`, status: run.SettlementStatusUnknown},
		{name: "tool evidence cannot settle definite failure", wire: `{"operation":"tool_call","diagnostic":"lost","usage_receipts":[{"id":"screen","source":"decision"}]}`, status: run.SettlementStatusFailed},
		{name: "malformed evidence", wire: `{"operation":"tool_call","diagnostic":"lost","evidence":{"contents":[{"type":"unknown"}]}}`, status: run.SettlementStatusUnknown},
		{name: "competing evidence variants", wire: `{"operation":"model_call","diagnostic":"lost","response":{"finish_reason":"stop"},"evidence":{}}`, status: run.SettlementStatusUnknown, model: true},
		{name: "unknown evidence cannot claim an outcome", wire: `{"operation":"model_call","diagnostic":"lost","usage_receipts":[{"id":"screen","source":"decision"}],"outcome":"succeeded"}`, status: run.SettlementStatusUnknown, model: true},
		{name: "model cannot decode tool evidence", wire: `{"operation":"tool_call","diagnostic":"lost","usage_receipts":[{"id":"screen","source":"decision"}]}`, status: run.SettlementStatusUnknown, model: true},
		{name: "tool cannot decode model evidence", wire: `{"operation":"model_call","diagnostic":"lost","usage_receipts":[{"id":"screen","source":"decision"}]}`, status: run.SettlementStatusUnknown},
		{name: "unknown without observed work is an interruption", wire: `{"operation":"model_call","diagnostic":"lost"}`, status: run.SettlementStatusUnknown, model: true},
	} {
		t.Run(row.name, func(t *testing.T) {
			var outcome run.Settlement
			if row.status == run.SettlementStatusFailed {
				failure := FailureDispatchRejected.Failure("rejected")
				outcome = mustValue(run.NewFailedSettlement(failure, mustValue(run.ParsePayload([]byte(row.wire)))))
			} else {
				outcome = mustValue(run.NewSettlement(row.status, mustValue(run.ParsePayload([]byte(row.wire)))))
			}
			var err error
			if row.model {
				_, err = DecodeModelSettlement(outcome)
			} else {
				_, err = DecodeToolSettlement(requested("tool", "call"), outcome)
			}
			if err == nil {
				t.Fatal("contradictory evidence was admitted")
			}
		})
	}
}

func TestCommittedEvidenceIsReadByTheOperationThatObservedIt(t *testing.T) {
	for _, op := range []operation{operationPrepare, operationModelCall, operationToolCall} {
		wire := `{"operation":"` + string(op) + `","diagnostic":"lost","usage_receipts":[{"id":"screen","source":"decision"}]}`
		read, err := op.read(mustValue(run.NewSettlement(run.SettlementStatusUnknown, mustValue(run.ParsePayload([]byte(wire))))))
		if err != nil || read.diagnostic != "lost" || len(read.Receipts) != 1 {
			t.Fatalf("%s evidence = %+v %v", op, read, err)
		}
	}
}

func TestSettlementProjectionsReadRecordedInterruption(t *testing.T) {
	var outcome run.Settlement
	if err := jsonv2.Unmarshal([]byte(`{"status":"unknown","failure":{"kind":"external","code":"runtime.dispatch.failed","message":"connection reset"}}`), &outcome); err != nil {
		t.Fatal(err)
	}
	model := mustValue(DecodeModelSettlement(outcome))
	if model.Outcome != ModelOutcomeUnknown || model.Failure != "connection reset" || model.Response != nil {
		t.Fatalf("model settlement = %+v", model)
	}
	tool := mustValue(DecodeToolSettlement(requested("tool", "call"), outcome))
	if tool.Outcome != ToolOutcomeUnknown || tool.Failure != "connection reset" || tool.Result != nil || tool.Evidence != nil {
		t.Fatalf("tool settlement = %+v", tool)
	}
	if _, err := DecodeModelSettlement(run.Settlement{}); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("empty model settlement: %v", err)
	}
	if _, err := DecodeToolSettlement(requested("tool", "call"), run.Settlement{}); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("empty tool settlement: %v", err)
	}
}
