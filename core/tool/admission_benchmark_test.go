package tool_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

type quoteReader struct{}

func (quoteReader) Definition() tool.Definition {
	return tool.Definition{Name: "quote", InputSchema: jsonschema.MustParse([]byte(`{"type":"object","properties":{"item":{"type":"string"}},"required":["item"]}`))}
}

func (quoteReader) InputValidator() func([]byte) error {
	return func(data []byte) error {
		if len(data) == 0 {
			return tool.ErrInvalidInvocation
		}
		return nil
	}
}

func (quoteReader) Call(_ context.Context, call tool.Invocation) (tool.Result, error) {
	return tool.Result{Output: tool.NewTextOutput(call.Arguments())}, nil
}

func BenchmarkToolAdmission(b *testing.B) {
	binding, err := tool.Bind(quoteReader{})
	if err != nil {
		b.Fatal(err)
	}
	for _, n := range []int{64, 65536} {
		req := tool.Request{Name: "quote", Arguments: `{"item":"` + strings.Repeat("a", n) + `"}`}
		b.Run(fmt.Sprintf("size=%d", n), func(b *testing.B) {
			invocation, err := binding.Contract().Prepare(req, tool.Admission{})
			if err != nil {
				b.Fatal(err)
			}
			b.Run("prepare", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if _, err := binding.Contract().Prepare(req, tool.Admission{}); err != nil {
						b.Fatal(err)
					}
				}
			})
			b.Run("inspect", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					if invocation.Arguments() != req.Arguments {
						b.Fatal("wrong args")
					}
				}
			})
			b.Run("prepareCall", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					admitted, err := binding.Contract().Prepare(req, tool.Admission{})
					if err != nil {
						b.Fatal(err)
					}
					result, err := binding.Call(b.Context(), admitted)
					if err != nil {
						b.Fatal(err)
					}
					if text, ok := result.Output.Text(); !ok || text != req.Arguments {
						b.Fatal("result mismatch")
					}
				}
			})
		})
	}
}

func BenchmarkSignatureDecode(b *testing.B) {
	type item struct {
		SKU      string `json:"sku"`
		Quantity int    `json:"quantity"`
	}
	type order struct {
		Items []item `json:"items"`
	}
	signature, err := tool.NewSignature[order, string]()
	if err != nil {
		b.Fatal(err)
	}
	const row = `{"sku":"paper","quantity":3}`
	for _, n := range []int{1, 256} {
		b.Run(fmt.Sprintf("items=%d", n), func(b *testing.B) {
			input := []byte(`{"items":[` + strings.Repeat(row+",", n-1) + row + `]}`)
			b.SetBytes(int64(len(input)))
			b.ReportAllocs()
			for b.Loop() {
				value, err := signature.Decode(input)
				if err != nil || len(value.Items) != n {
					b.Fatalf("decoded %d items: %v", len(value.Items), err)
				}
			}
		})
	}
}

func BenchmarkGuardedInvocation(b *testing.B) {
	for _, n := range []int{64, 65536} {
		request := tool.Request{Name: "quote", Arguments: `{"item":"` + strings.Repeat("a", n) + `"}`}
		guard, err := tool.NewGuard(tool.GuardConfig{Authorizer: tool.AuthorizerFunc(func(_ context.Context, input tool.Authorization) (bool, error) {
			return input.Arguments() == request.Arguments, nil
		})})
		if err != nil {
			b.Fatal(err)
		}
		bound, err := tool.Bind(tool.Wrap(quoteReader{}, guard.Call))
		if err != nil {
			b.Fatal(err)
		}
		b.Run(fmt.Sprintf("size=%d", n), func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				inv, err := bound.Contract().Prepare(request, tool.Admission{})
				if err != nil {
					b.Fatal(err)
				}
				result, err := bound.Call(b.Context(), inv)
				if err != nil {
					b.Fatal(err)
				}
				if text, ok := result.Output.Text(); !ok || text != request.Arguments {
					b.Fatal("changed arguments")
				}
			}
		})
	}
}
