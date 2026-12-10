package approval_test

import (
	"context"
	"testing"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/tools/approval"
)

type waitingTool struct{ calls int }

func (*waitingTool) Definition() tool.Definition {
	return tool.Definition{Name: "purchase", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}
}

func (w *waitingTool) Call(_ context.Context, invocation tool.Invocation) (tool.Result, error) {
	w.calls++
	if answer, ok := invocation.Continuation(); ok {
		return tool.Result{Output: tool.NewTextOutput(string(answer.Response()))}, nil
	}
	schema, err := jsonschema.For[string]()
	if err != nil {
		return tool.Result{}, err
	}
	pending, err := tool.NewInputRequest(tool.InputRequestConfig{Prompt: []byte(`"address"`), ResponseSchema: schema, ContinuationState: []byte(`{"step":1}`)})
	if err != nil {
		return tool.Result{}, err
	}
	return tool.Result{InputRequest: &pending}, nil
}

func TestApprovalRejectsReboundAnswersAndResumesFurtherQuestions(t *testing.T) {
	executable := new(waitingTool)
	wrapper, err := approval.New(approval.Config{Tool: executable, Prompt: "Confirm this purchase."})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := tool.Bind(wrapper)
	if err != nil {
		t.Fatal(err)
	}
	call := func(id tool.IdempotencyKey, input string, continuation *tool.Continuation) (tool.Result, error) {
		t.Helper()
		admitted, previewErr := binding.Contract().Prepare(tool.Request{Name: "purchase", Arguments: input}, tool.Admission{IdempotencyKey: id, Continuation: continuation})
		if previewErr != nil {
			t.Fatal(previewErr)
		}
		return binding.Call(t.Context(), admitted)
	}
	first, err := call("same", `{"order":"one"}`, nil)
	if err != nil || first.InputRequest == nil || executable.calls != 0 {
		t.Fatalf("approval wait = %+v, %v", first, err)
	}
	yes, err := first.InputRequest.Continuation([]byte(`true`))
	if err != nil {
		t.Fatal(err)
	}
	no, err := first.InputRequest.Continuation([]byte(`false`))
	if err != nil {
		t.Fatal(err)
	}
	for _, trial := range []struct {
		key    tool.IdempotencyKey
		input  string
		answer *tool.Continuation
	}{
		{"different", `{"order":"one"}`, &yes},
		{"same", `{"order":"two"}`, &yes},
		{"same", `{"order":"one"}`, &no},
		{"", `{"order":"one"}`, nil},
	} {
		_, checkErr := call(trial.key, trial.input, trial.answer)
		if failure, ok := tool.ClassifyFailure(checkErr); !ok || failure.Kind() != tool.FailureKindRejected || executable.calls != 0 {
			t.Fatalf("invalid approval ran the tool: %v, calls=%d", checkErr, executable.calls)
		}
	}
	next, err := call("same", `{"order":"one"}`, &yes)
	if err != nil || next.InputRequest == nil || string(next.InputRequest.Prompt()) != `"address"` || executable.calls != 1 {
		t.Fatalf("inner question = %+v, %v", next, err)
	}
	address, err := next.InputRequest.Continuation([]byte(`"example"`))
	if err != nil {
		t.Fatal(err)
	}
	result, err := call("same", `{"order":"one"}`, &address)
	text, _ := result.Output.Text()
	if err != nil || text != `"example"` || executable.calls != 2 {
		t.Fatalf("inner response = %s, %v", text, err)
	}
}
