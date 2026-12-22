package interaction

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/metering"
)

func TestModelSettlementKeepsDefiniteFailureEvidence(t *testing.T) {
	definition := mustValue(newDefinition(Config{Name: "test.failure", Description: "Settle failed model calls."}))
	for _, test := range []struct {
		name    string
		cause   error
		outcome ModelOutcome
	}{
		{name: "not executed", cause: &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("request rejected")}, outcome: ModelOutcomeNotExecuted},
		{name: "definite failure", cause: &invocation.Failure{Kind: invocation.FailureFailed, Cause: errors.New("provider refused completion")}, outcome: ModelOutcomeFailed},
	} {
		t.Run(test.name, func(t *testing.T) {
			settlement := mustValue(DecodeModelSettlement(mustValue(definition.settleFailure(operationModelCall, test.cause, observedWork{}))))
			if settlement.Outcome != test.outcome || settlement.Failure != test.cause.Error() || settlement.Response != nil || settlement.Validate() != nil {
				t.Fatalf("settlement=%+v, want %s", settlement, test.outcome)
			}
		})
	}
}

func TestAnUnexplainedAttemptIsLeftToTheRuntime(t *testing.T) {
	cause := errors.New("lost response")
	for _, op := range []operation{operationPrepare, operationModelCall, operationToolCall} {
		if settled, err := op.settleFailure(op.classify(cause), cause, observedWork{}); settled.Valid() || !errors.Is(err, cause) {
			t.Fatalf("%s recorded an interruption of its own: %+v %v", op, settled, err)
		}
	}
}

func TestFailedSettlementKeepsCompletedGenerationAcrossPersistence(t *testing.T) {
	response := finalResponse("generated before commit failed")
	response.Metadata = &chat.ResponseMetadata{Usage: &chat.Usage{InputTokens: 17, OutputTokens: 5}}
	cause := &invocation.Failure{Kind: invocation.FailureFailed, Cause: errors.New("history commit rejected")}
	settled := mustValue(operationModelCall.settleFailure(FailureModelFailed, cause, observedWork{Response: response}))
	failure, found := settled.Failure()
	if !found || failure.Message() != cause.Error() || settled.Status() != run.SettlementStatusFailed {
		t.Fatal("definite failure diagnostic escaped its run owner")
	}
	encoded := mustValue(jsonv2.Marshal(settled))
	var restored run.Settlement
	if err := jsonv2.Unmarshal(encoded, &restored); err != nil {
		t.Fatal(err)
	}
	response.Metadata.Usage.InputTokens = 99
	projected := mustValue(DecodeModelSettlement(restored))
	if projected.Outcome != ModelOutcomeFailed || projected.Failure != failure.Message() || projected.Response.Text() != "generated before commit failed" || projected.Response.Metadata.Usage.TotalTokens() != 22 {
		t.Fatalf("completed work was lost or advanced separately: %+v", projected)
	}
	if _, err := DecodeToolSettlement(requested("tool", "call"), restored); err == nil {
		t.Fatal("tool projection admitted model-owned generation")
	}
}

func TestModelSettlementRejectsCompetingOrMissingEvidence(t *testing.T) {
	response := &chat.Response{FinishReason: chat.FinishReasonStop}
	for _, test := range []struct {
		name       string
		settlement ModelSettlement
		valid      bool
	}{
		{name: "response", settlement: ModelSettlement{Outcome: ModelOutcomeSucceeded, Response: response}, valid: true},
		{name: "unknown without diagnostic", settlement: ModelSettlement{Outcome: ModelOutcomeUnknown}, valid: true},
		{name: "generation before failed postprocessing", settlement: ModelSettlement{Outcome: ModelOutcomeFailed, Response: response, Failure: "commit rejected"}, valid: true},
		{name: "generation before uncertain postprocessing", settlement: ModelSettlement{Outcome: ModelOutcomeUnknown, Response: response, Failure: "commit unknown"}, valid: true},
		{name: "missing outcome", settlement: ModelSettlement{Response: response}},
		{name: "unobserved is not a settlement", settlement: ModelSettlement{Outcome: ModelOutcome("unobserved")}},
		{name: "success without response", settlement: ModelSettlement{Outcome: ModelOutcomeSucceeded}},
		{name: "success with failure", settlement: ModelSettlement{Outcome: ModelOutcomeSucceeded, Response: response, Failure: "failed"}},
		{name: "invalid response", settlement: ModelSettlement{Outcome: ModelOutcomeSucceeded, Response: &chat.Response{}}},
		{name: "invalid failure response", settlement: ModelSettlement{Outcome: ModelOutcomeFailed, Response: &chat.Response{}, Failure: "failed"}},
		{name: "failure without diagnostic", settlement: ModelSettlement{Outcome: ModelOutcomeFailed}},
		{name: "not executed with response", settlement: ModelSettlement{Outcome: ModelOutcomeNotExecuted, Response: response, Failure: "rejected"}},
		{name: "not executed after metered work", settlement: ModelSettlement{
			Outcome: ModelOutcomeNotExecuted, Failure: "rejected",
			Receipts: []metering.Receipt{{ID: "judge", Source: metering.Decision, Counts: metering.Counts{Input: metering.Reported(1), Output: metering.Reported(0)}}},
		}},
		{name: "invalid auxiliary charge", settlement: ModelSettlement{Outcome: ModelOutcomeSucceeded, Response: response, Receipts: []metering.Receipt{{}}}},
		{name: "unknown with response", settlement: ModelSettlement{Outcome: ModelOutcomeUnknown, Response: response}},
		{name: "untrimmed diagnostic", settlement: ModelSettlement{Outcome: ModelOutcomeUnknown, Failure: " failed "}},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := test.settlement.Validate()
			if test.valid && err != nil || !test.valid && !errors.Is(err, ErrInvalidModelSettlement) {
				t.Fatalf("settlement=%+v validation=%v", test.settlement, err)
			}
		})
	}
}

func TestModelMiddlewareReceiptsSurviveEveryOutcome(t *testing.T) {
	receipt := metering.Receipt{ID: "screen", Source: metering.Decision, Counts: metering.Counts{Input: metering.Reported(7), Output: metering.Reported(0)}}
	call := testInput().view()
	for _, scenario := range []struct {
		name      string
		failure   invocation.FailureKind
		completed bool
		outcome   ModelOutcome
	}{
		{"ok", invocation.FailureNone, true, ModelOutcomeSucceeded},
		{"failed", invocation.FailureFailed, false, ModelOutcomeFailed},
		{"after completion", invocation.FailureFailed, true, ModelOutcomeFailed},
		{"unknown", invocation.FailureUnknown, true, ModelOutcomeUnknown},
		{"claimed non-execution after metered work", invocation.FailureNotExecuted, false, ModelOutcomeUnknown},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			config := Config{Name: "usage.boundary", Description: "Meter nested model calls.", Model: CallModel(chat.ModelFunc(func(ctx context.Context, _ *chat.Request) (*chat.Response, error) {
				for range 2 {
					if err := metering.FromContext(ctx).Record(receipt); err != nil {
						return nil, err
					}
				}
				var response *chat.Response
				if scenario.completed {
					response = finalResponse("generated")
				}
				if scenario.failure != invocation.FailureNone {
					return response, &invocation.Failure{Kind: scenario.failure, Cause: errors.New("pipeline stopped")}
				}
				return response, nil
			}))}
			d := mustValue(newDispatcher(mustValue(newDefinition(config)), config))
			settlement := mustValue(d.dispatchModel(t.Context(), call, nil))
			evidence := mustValue(DecodeModelSettlement(settlement))
			receipts := evidence.Receipts
			if len(receipts) != 1 || receipts[0].ID != receipt.ID || receipts[0].Counts.Input != metering.Reported(7) || evidence.Outcome != scenario.outcome || (evidence.Response != nil) != scenario.completed {
				t.Fatalf("model = %+v, receipts = %+v", evidence, receipts)
			}
			config.MaxResponseBytes = settlement.Payload().Size() - 1
			bounded := mustValue(newDispatcher(mustValue(newDefinition(config)), config))
			if got, err := bounded.dispatchModel(t.Context(), call, nil); got.Valid() || !errors.Is(err, ErrModelResponseTooLarge) {
				t.Fatalf("oversize model evidence survived: %+v %v", got, err)
			}
		})
	}
}

func TestSettlementAdmitsOnlyUniqueOrderedReceipts(t *testing.T) {
	a := metering.Receipt{ID: "a", Source: metering.Decision}
	b := metering.Receipt{ID: "b", Source: metering.Summary}
	for _, receipts := range [][]metering.Receipt{{b, a}, {a, a}} {
		result := resultEnvelope{ModelResult: finalResponse("yes"), Receipts: receipts}
		if _, err := result.settlement(); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("published noncanonical receipts %v: %v", receipts, err)
		}
		raw := mustValue(run.EncodePayload(result))
		settled := mustValue(run.NewSettlement(run.SettlementStatusSucceeded, raw))
		if _, err := DecodeModelSettlement(settled); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("imported noncanonical receipts %v: %v", receipts, err)
		}
	}
}

func TestAuxiliaryUsageAcceptsOnlyIdenticalObservations(t *testing.T) {
	ctx, observed := recordAuxiliary(t.Context())
	reported := metering.Receipt{ID: "a", Source: metering.Decision, Counts: metering.Counts{Output: metering.Reported(7)}}
	for range 2 {
		if err := metering.FromContext(ctx).Record(reported); err != nil {
			t.Fatal(err)
		}
	}
	changed := reported
	changed.Counts.Input = metering.Reported(0)
	if err := metering.FromContext(ctx).Record(changed); !errors.Is(err, ErrInvalidProtocol) {
		t.Fatalf("reclassified missing input as an explicit zero: %v", err)
	}
	if got := observed.receipts(); len(got) != 1 || got[0] != reported {
		t.Fatalf("receipt was replaced: %+v", got)
	}
}

func TestPreparationRejectsAllEvidenceOnInvalidReceipts(t *testing.T) {
	failure := FailureContextRejected.Failure("preparation failed")
	evidence := observedWork{Receipts: []metering.Receipt{{ID: "b", Source: metering.Summary}, {ID: "a", Source: metering.Summary}}}
	outcome := mustValue(run.NewFailedSettlement(failure, mustValue(run.EncodePayload(evidence))))
	if receipts, err := DecodePreparationReceipts(outcome); !errors.Is(err, ErrInvalidProtocol) || receipts != nil {
		t.Fatalf("rejected preparation leaked invalid receipts: %v %v", receipts, err)
	}
}
