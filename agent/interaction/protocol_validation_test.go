package interaction

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestModelEffectConstructionRejectsAmbiguousOrInvalidAuthority(t *testing.T) {
	request := Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("run"))}}
	id, err := run.ParseSignalID("signal:steer")
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name  string
		call  modelRequest
		other *toolDispatchRequest
	}{
		{"missing sequence", modelRequest{Request: workingContext{Input: request}}, nil},
		{"empty request", modelRequest{ModelCallSequence: 1}, nil},
		{"second operation", modelRequest{ModelCallSequence: 1, Request: workingContext{Input: request}}, &toolDispatchRequest{Call: chat.ToolCall{ID: "call", Name: "inspect", Arguments: `{}`}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			model := ModelCallIntent{Sequence: test.call.ModelCallSequence, Request: test.call.Request.view()}
			for _, envelope := range []effectEnvelope{
				{ModelCall: &model, ToolCall: test.other},
				{Preparation: &test.call, ToolCall: test.other},
			} {
				if _, err := envelope.effect(unrepeatable); !errors.Is(err, ErrInvalidProtocol) {
					t.Fatalf("invalid dispatch command accepted: %v", err)
				}
			}
		})
	}
	for _, call := range []ModelCallIntent{
		{Sequence: 1, Request: &chat.Request{Messages: request.Messages, Tools: []tool.Definition{{}}}},
		{Sequence: 1, Request: &chat.Request{Messages: request.Messages, ToolChoice: &chat.ToolChoice{Mode: chat.ToolChoiceAuto}}},
		{Sequence: 1, Request: request.view(), AppliedSteerSignalIDs: []run.SignalID{id, id}},
		{Sequence: 1, Request: request.view(), AppliedSteerSignalIDs: []run.SignalID{{}}},
		{Sequence: 1, Request: request.view(), Annotation: mustValue(run.EncodePayload("orphan"))},
		{Sequence: 1},
	} {
		if _, err := (effectEnvelope{ModelCall: &call}).effect(unrepeatable); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("invalid model call accepted: %+v, %v", call, err)
		}
	}
}

func TestToolEffectConstructionRequiresItsExactContinuationContract(t *testing.T) {
	call := chat.ToolCall{ID: "call", Name: "inspect", Arguments: `{}`}
	request, err := newInputRequest([]byte(`"approve"`), []byte(`{"type":"boolean"}`), []byte(`null`))
	if err != nil {
		t.Fatal(err)
	}
	for _, invocation := range []toolDispatchRequest{
		{},
		{Call: call, Resume: &toolResume{InputResponse: []byte(`true`)}},
		{Call: call, Resume: &toolResume{Reference: testTurn(1).EffectID(0), InputResponse: []byte(`true`)}},
		{Call: call, Resume: &toolResume{Reference: testTurn(1).EffectID(0), InputRequest: request, InputResponse: []byte(`"yes"`)}},
	} {
		if _, err := invocation.effect(toolManifest{}); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("invalid continuation admitted: %+v", invocation)
		}
	}
}

func TestDispatchAndObservationRejectTheSameInvalidAnswer(t *testing.T) {
	question := mustValue(newInputRequest([]byte(`"confirm"`), []byte(`{"type":"boolean"}`), []byte(`{"step":2}`)))
	resume := &toolResume{Reference: testTurn(1).EffectID(0), InputRequest: question, InputResponse: []byte(`"yes"`)}
	envelope := effectEnvelope{ToolCall: &toolDispatchRequest{Call: requested("inspect", "one"), Resume: resume}}
	invalid := mustValue(run.EncodePayload(envelope))
	if _, answer, err := decodeDispatch(invalid); answer != nil || !errors.Is(err, tool.ErrInvalidInputRequest) {
		t.Fatalf("invalid answer reached dispatch: %v", err)
	}
	if _, err := decodeEffect(invalid); !errors.Is(err, ErrInvalidProtocol) || !errors.Is(err, tool.ErrInvalidInputRequest) {
		t.Fatalf("observer lost the answer error: %v", err)
	}
	resume.InputResponse = []byte("false")
	_, answer, err := decodeDispatch(mustValue(run.EncodePayload(envelope)))
	if err != nil || answer == nil || string(answer.State()) != `{"step":2}` || string(answer.Response()) != "false" {
		t.Fatalf("valid continuation changed at dispatch: %v", err)
	}
}

func TestPreparedContextRejectsUnusableMessages(t *testing.T) {
	for _, replacement := range [][]chat.Message{{}, {{}}} {
		err := (PreparedContext{Messages: replacement}).validate()
		if !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("invalid replacement accepted: %+v, %v", replacement, err)
		}
	}
}

func TestToolSettlementRejectsMissingOrUnusableInputContract(t *testing.T) {
	for _, result := range []toolDispatchResult{{}, {InputRequest: new(tool.InputRequest)}} {
		if settlement, err := result.settlement(); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("invalid continuation settlement accepted: %+v, %v", settlement, err)
		}
	}
}
