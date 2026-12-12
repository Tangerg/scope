package tool_test

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

type confirmingTool struct{}

func (confirmingTool) Definition() tool.Definition {
	return tool.Definition{Name: "confirm", InputSchema: jsonschema.MustParse(json.RawMessage(`{"type":"object"}`))}
}

func (confirmingTool) Call(_ context.Context, invocation tool.Invocation) (tool.Result, error) {
	if continuation, resumed := invocation.Continuation(); resumed {
		return tool.Result{Output: tool.NewTextOutput(string(continuation.State()) + ":" + string(continuation.Response()))}, nil
	}
	schema, err := jsonschema.Parse([]byte(`{"const":9007199254740993}`))
	if err != nil {
		return tool.Result{}, err
	}
	request, err := tool.NewInputRequest(tool.InputRequestConfig{Prompt: []byte(`"confirm"`), ResponseSchema: schema, ContinuationState: []byte(`{"id":9007199254740993}`)})
	return tool.Result{InputRequest: &request}, err
}

func TestExplicitContinuationSurvivesWireAndIsFrozenAtPrepare(t *testing.T) {
	binding, err := tool.Bind(confirmingTool{})
	if err != nil {
		t.Fatal(err)
	}
	call := tool.Request{Name: "confirm", Arguments: `{}`}
	initial, err := binding.Contract().Prepare(call, tool.Admission{})
	if err != nil {
		t.Fatal(err)
	}
	result, err := binding.Call(t.Context(), initial)
	if err != nil {
		t.Fatal(err)
	}
	if validationErr := result.Validate(); validationErr != nil || result.InputRequest == nil {
		t.Fatalf("result=%+v error=%v", result, validationErr)
	}
	encoded, err := jsonv2.Marshal(result.InputRequest)
	if err != nil {
		t.Fatal(err)
	}
	var request tool.InputRequest
	if decodeErr := jsonv2.Unmarshal(encoded, &request); decodeErr != nil {
		t.Fatal(decodeErr)
	}
	if _, answerErr := request.Continuation([]byte(`9007199254740992`)); !errors.Is(answerErr, tool.ErrInvalidInputRequest) {
		t.Fatalf("rounded answer=%v", answerErr)
	}
	continuation, err := request.Continuation([]byte(`9007199254740993`))
	if err != nil {
		t.Fatal(err)
	}
	resumed, err := binding.Contract().Prepare(call, tool.Admission{Continuation: &continuation})
	if err != nil {
		t.Fatal(err)
	}
	continuation = tool.Continuation{}
	completed, err := binding.Call(t.Context(), resumed)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := completed.Output.Text()
	if text != `{"id":9007199254740993}:9007199254740993` || completed.InputRequest != nil {
		t.Fatalf("completed=%+v", completed)
	}
	again, err := binding.Contract().Prepare(call, tool.Admission{})
	if err != nil {
		t.Fatal(err)
	}
	if _, resumed := again.Continuation(); resumed {
		t.Fatal("new call inherited continuation")
	}
	if _, err := binding.Contract().Prepare(call, tool.Admission{Continuation: &continuation}); !errors.Is(err, tool.ErrInvalidInvocation) {
		t.Fatalf("zero continuation=%v", err)
	}
	if err := (tool.Result{Output: tool.NewTextOutput("complete"), InputRequest: &request}).Validate(); !errors.Is(err, tool.ErrInvalidResult) {
		t.Fatalf("ambiguous result=%v", err)
	}
}

func TestInputRequestAdmissionRejectsInvalidWireWithoutReplacingValue(t *testing.T) {
	var zero tool.InputRequest
	if _, err := zero.Continuation([]byte(`true`)); !errors.Is(err, tool.ErrInvalidInputRequest) {
		t.Fatal(err)
	}
	schema, err := jsonschema.Parse([]byte(`true`))
	if err != nil {
		t.Fatal(err)
	}
	valid := tool.InputRequestConfig{Prompt: []byte(`{}`), ResponseSchema: schema, ContinuationState: []byte(`null`)}
	for _, invalid := range []tool.InputRequestConfig{{}, {Prompt: []byte(`{}`), ContinuationState: []byte(`null`)}, {Prompt: []byte(`{}`), ResponseSchema: schema}, {Prompt: []byte(`{`), ResponseSchema: schema, ContinuationState: []byte(`null`)}} {
		if _, configErr := tool.NewInputRequest(invalid); !errors.Is(configErr, tool.ErrInvalidInputRequest) {
			t.Fatalf("invalid config accepted: %v", configErr)
		}
	}
	request, err := tool.NewInputRequest(valid)
	if err != nil {
		t.Fatal(err)
	}
	for _, wire := range []string{`null`, `{}`, `{"prompt":{},"response_schema":{"type":"invalid"},"continuation_state":null}`, `{"prompt":{},"response_schema":true,"continuation_state":null,"extra":true}`} {
		if err := jsonv2.Unmarshal([]byte(wire), &request); err == nil {
			t.Fatalf("accepted %s", wire)
		}
		if !request.Valid() {
			t.Fatal("failed decode replaced valid request")
		}
	}
}

func TestInputRequestEqualityComparesNormalizedMembers(t *testing.T) {
	schema, err := jsonschema.Parse([]byte(`{"type":"string"}`))
	if err != nil {
		t.Fatal(err)
	}
	request := func(prompt, state string) tool.InputRequest {
		t.Helper()
		value, err := tool.NewInputRequest(tool.InputRequestConfig{Prompt: []byte(prompt), ResponseSchema: schema, ContinuationState: []byte(state)})
		if err != nil {
			t.Fatal(err)
		}
		return value
	}
	base := request(`{"a":1,"b":2}`, `{"step":1}`)
	if !base.Equal(request(` { "b": 2, "a": 1 } `, `{"step":1}`)) {
		t.Fatal("equivalent prompts compared unequal")
	}
	if base.Equal(request(`{"a":1,"b":3}`, `{"step":1}`)) || base.Equal(request(`{"a":1,"b":2}`, `{"step":2}`)) || base.Equal(tool.InputRequest{}) {
		t.Fatal("different requests compared equal")
	}
}

func TestContinuationIsolatedFromRequestAndCallerWrites(t *testing.T) {
	config := tool.InputRequestConfig{
		Prompt:            []byte(`"Approve?"`),
		ResponseSchema:    jsonschema.MustParse([]byte(`{"type":"boolean"}`)),
		ContinuationState: []byte(`{"step":1}`),
	}
	request, err := tool.NewInputRequest(config)
	if err != nil {
		t.Fatal(err)
	}
	config.Prompt[0] = '['
	config.ContinuationState[0] = '['
	accepted := []byte("true")
	answer, err := request.Continuation(accepted)
	if err != nil {
		t.Fatal(err)
	}
	accepted[0] = 'n'
	request.State()[0] = '['
	answer.State()[0] = '['
	answer.Response()[0] = '['
	if string(request.Prompt()) != `"Approve?"` || string(request.State()) != `{"step":1}` {
		t.Fatal("caller mutation escaped into the request")
	}
	replacement := []byte(`{"prompt":null,"response_schema":false,"continuation_state":{"step":2}}`)
	if err := jsonv2.Unmarshal(replacement, &request); err != nil {
		t.Fatal(err)
	}
	if string(answer.State()) != `{"step":1}` || string(answer.Response()) != "true" {
		t.Fatal("the admitted answer or checkpoint changed after replacement")
	}
	if _, err := request.Continuation([]byte("true")); !errors.Is(err, tool.ErrInvalidInputRequest) {
		t.Fatalf("replacement schema was not enforced: %v", err)
	}
}
