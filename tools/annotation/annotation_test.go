package annotation_test

import (
	"context"
	"fmt"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/tools/annotation"
)

type referenceTool struct{}

func (referenceTool) Definition() tool.Definition {
	return tool.Definition{Name: "quote", InputSchema: jsonschema.MustParse([]byte(`{"type":"object","properties":{"order":{"$ref":"#/$defs/order"}},"required":["order"],"additionalProperties":false,"$defs":{"order":{"type":"integer","minimum":1}}}`))}
}

func (referenceTool) Call(_ context.Context, invocation tool.Invocation) (tool.Result, error) {
	return tool.Result{Output: tool.NewTextOutput(string(invocation.Arguments()))}, nil
}

func TestAnnotationPreservesAReferencedBusinessSchema(t *testing.T) {
	var observed annotation.Annotation
	executable, err := annotation.New(annotation.Config{Tool: referenceTool{}, Observe: func(_ context.Context, value annotation.Annotation) { observed = value }})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := tool.Bind(executable)
	if err != nil {
		t.Fatal(err)
	}
	key := tool.IdempotencyKey("actual-call")
	for _, id := range []int{0, 2} {
		invocation, err := bound.Contract().Prepare(tool.Request{Name: "quote", Arguments: fmt.Sprintf(`{"arguments":{"order":%d},"purpose":"Review the quote"}`, id)}, tool.Admission{IdempotencyKey: key})
		if id == 0 {
			if _, rejected := tool.ClassifyInputRejection(err); !rejected {
				t.Fatalf("invalid business arguments: %v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		result, err := bound.Call(t.Context(), invocation)
		text, _ := result.Output.Text()
		if err != nil || text != `{"order":2}` || observed.Call != key || observed.Purpose != "Review the quote" {
			t.Fatalf("result = %s, annotation = %+v, err = %v", text, observed, err)
		}
	}
}
