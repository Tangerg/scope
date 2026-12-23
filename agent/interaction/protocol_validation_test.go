package interaction

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestModelEffectConstructionRejectsAmbiguousOrInvalidAuthority(t *testing.T) {
	whole := wholeContext(testInput())
	for _, test := range []struct {
		name     string
		sequence uint64
		other    *toolDispatch
	}{
		{"missing sequence", 0, nil},
		{"second operation", 1, &toolDispatch{ToolCallIntent: ToolCallIntent{ModelCallSequence: 1, Call: chat.ToolCall{ID: "call", Name: "inspect", Arguments: `{}`}}}},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, envelope := range []effectEnvelope{
				{ModelCall: &modelDispatch{ModelCallIntent: ModelCallIntent{Sequence: test.sequence}, Context: whole}, ToolCall: test.other},
				{Preparation: &preparationDispatch{Sequence: test.sequence, Context: whole}, ToolCall: test.other},
			} {
				if _, err := envelope.effect(unrepeatable); !errors.Is(err, ErrInvalidProtocol) {
					t.Fatalf("invalid dispatch command accepted: %v", err)
				}
			}
		})
	}
	for _, call := range []modelDispatch{
		{ModelCallIntent: ModelCallIntent{Sequence: 1}, Context: wholeContext(testInput(), tool.Definition{})},
		{ModelCallIntent: ModelCallIntent{Sequence: 1, Annotation: must(run.EncodePayload("orphan"))}, Context: whole},
	} {
		if _, err := (effectEnvelope{ModelCall: &call}).effect(unrepeatable); !errors.Is(err, ErrInvalidProtocol) {
			t.Fatalf("invalid model call accepted: %+v, %v", call, err)
		}
	}
}

func TestToolEffectConstructionRequiresItsExactContinuationContract(t *testing.T) {
	call := chat.ToolCall{ID: "call", Name: "inspect", Arguments: `{}`}
	original := ToolCallIntent{ModelCallSequence: 1, Call: call}
	continued := original
	continued.ContinuationOf = testTurn(1).EffectID(0)
	question := must(newInputRequest([]byte(`"approve"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	answered := &toolResume{InputRequest: question, InputResponse: []byte(`true`)}
	for _, valid := range []toolDispatch{{ToolCallIntent: original}, {ToolCallIntent: continued, Resume: answered}} {
		if _, err := valid.effect(toolManifest{}); err != nil {
			t.Fatalf("%+v: %v", valid, err)
		}
	}
	for name, dispatch := range map[string]toolDispatch{
		"no call":                        {},
		"no model call":                  {ToolCallIntent: ToolCallIntent{Call: call}},
		"an answer to no original call":  {ToolCallIntent: original, Resume: answered},
		"a continuation without answer":  {ToolCallIntent: continued},
		"an answer to no question":       {ToolCallIntent: continued, Resume: &toolResume{InputResponse: []byte(`true`)}},
		"an answer outside its contract": {ToolCallIntent: continued, Resume: &toolResume{InputRequest: question, InputResponse: []byte(`"yes"`)}},
	} {
		if _, err := dispatch.effect(toolManifest{}); !errors.Is(err, ErrInvalidProtocol) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDispatchAndObservationRejectTheSameInvalidAnswer(t *testing.T) {
	question := must(newInputRequest([]byte(`"confirm"`), []byte(`{"type":"boolean"}`), []byte(`{"step":2}`)))
	resume := &toolResume{InputRequest: question, InputResponse: []byte(`"yes"`)}
	envelope := effectEnvelope{ToolCall: &toolDispatch{
		ToolCallIntent: ToolCallIntent{ModelCallSequence: 1, Call: requested("inspect", "one"), ContinuationOf: testTurn(1).EffectID(0)}, Resume: resume,
	}}
	invalid := must(run.EncodePayload(envelope))
	if _, answer, err := decodeDispatch(invalid); answer != nil || !errors.Is(err, tool.ErrInvalidInputRequest) {
		t.Fatalf("invalid answer reached dispatch: %v", err)
	}
	if _, err := decodeEffect(invalid); !errors.Is(err, ErrInvalidProtocol) || !errors.Is(err, tool.ErrInvalidInputRequest) {
		t.Fatalf("observer lost the answer error: %v", err)
	}
	resume.InputResponse = []byte("false")
	_, answer, err := decodeDispatch(must(run.EncodePayload(envelope)))
	if err != nil || answer == nil || string(answer.State()) != `{"step":2}` || string(answer.Response()) != "false" {
		t.Fatalf("valid continuation changed at dispatch: %v", err)
	}
}

func TestPreparedContextRejectsUnusableMessages(t *testing.T) {
	for _, replacement := range [][]chat.Message{{}, {{}}} {
		err := (PreparedContext{Messages: replacement}).validate(new(definition))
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
