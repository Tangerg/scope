package tools_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/tools/annotation"
	"github.com/Tangerg/scope/tools/approval"
	"github.com/Tangerg/scope/tools/outputlimit"
)

type quoteTool struct {
	accepted     string
	declarations int
	calls        int
}

func (*quoteTool) Definition() tool.Definition {
	return tool.Definition{Name: "quote", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}
}

func (q *quoteTool) InputValidator() func([]byte) error {
	q.declarations++
	accepted := q.accepted
	if accepted == "" {
		panic("private configuration")
	}
	return func(input []byte) error {
		if string(input) == accepted {
			return nil
		}
		rejection, err := tool.NewInputRejection(tool.InputRejectionConfig{Message: "quote unavailable"})
		if err != nil {
			return err
		}
		return rejection
	}
}

func (q *quoteTool) Call(_ context.Context, invocation tool.Invocation) (tool.Result, error) {
	q.calls++
	return tool.Result{Output: tool.NewTextOutput(invocation.Arguments())}, nil
}

func TestDecoratorsKeepTheRuleFrozenBeforeApproval(t *testing.T) {
	const original = `{"item":1}`
	source := &quoteTool{accepted: original}
	gate, err := approval.New(approval.Config{Tool: source, Prompt: "Request this quote?"})
	if err != nil {
		t.Fatal(err)
	}
	source.accepted = `{"item":2}`
	var observed annotation.Annotation
	proposal, err := annotation.New(annotation.Config{Tool: gate, Observe: func(_ context.Context, value annotation.Annotation) { observed = value }})
	if err != nil {
		t.Fatal(err)
	}
	limited, err := outputlimit.New(outputlimit.Config{Tool: proposal, MaxBytes: 512})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := tool.Bind(limited)
	if err != nil {
		t.Fatal(err)
	}
	prepare := func(input, purpose string, answer *tool.Continuation) (tool.Invocation, error) {
		request := tool.Request{Name: "quote", Arguments: fmt.Sprintf(`{"arguments":%s,"purpose":%q}`, input, purpose)}
		return bound.Contract().Prepare(request, tool.Admission{IdempotencyKey: "quote-1", Continuation: answer})
	}
	purpose := strings.Repeat("价", 240)
	for _, invalid := range []struct{ input, purpose string }{
		{original, purpose + "格"}, {original, "   "}, {source.accepted, "review"},
	} {
		_, prepareErr := prepare(invalid.input, invalid.purpose, nil)
		if _, public := tool.ClassifyInputRejection(prepareErr); !public {
			t.Fatalf("invalid proposal reached execution or lost public rejection: %v", prepareErr)
		}
	}
	if observed.Tool != "" || source.calls != 0 {
		t.Fatal("admission triggered the observer or the delegate")
	}
	first, err := prepare(original, purpose, nil)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := bound.Call(t.Context(), first)
	if err != nil || pending.InputRequest == nil || source.calls != 0 || observed.Purpose != purpose {
		t.Fatalf("approval lost the admitted purpose or executed early: %v", err)
	}
	yes, err := pending.InputRequest.Continuation([]byte("true"))
	if err != nil {
		t.Fatal(err)
	}
	resume, err := prepare(original, purpose, &yes)
	if err != nil {
		t.Fatal(err)
	}
	complete, err := bound.Call(t.Context(), resume)
	if text, ok := complete.Output.Text(); err != nil || !ok || text != original || source.calls != 1 {
		t.Fatalf("resumed output=%q calls=%d err=%v", text, source.calls, err)
	}
	if source.declarations != 1 {
		t.Fatalf("input validator declared %d times across the decorator chain", source.declarations)
	}
}

func TestDecoratorAdmissionContainsInvalidDeclarations(t *testing.T) {
	if _, err := approval.New(approval.Config{Tool: new(quoteTool), Prompt: "Approve?"}); !errors.Is(err, tool.ErrInvalidTool) || strings.Contains(err.Error(), "private configuration") {
		t.Fatalf("validator declaration escaped binding: %v", err)
	}
	for _, prompt := range []string{" ", string([]byte{0xff}), strings.Repeat("a", 1025)} {
		if _, err := approval.New(approval.Config{Tool: &quoteTool{accepted: "{}"}, Prompt: prompt}); err == nil {
			t.Fatal("admitted an unusable approval prompt")
		}
	}
}
