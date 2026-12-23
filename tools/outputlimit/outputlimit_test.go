package outputlimit_test

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/Tangerg/scope/core/content"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/tools/outputlimit"
)

type archive struct {
	key    tool.IdempotencyKey
	output tool.Output
	ref    string
	err    error
}

func (a *archive) Save(_ context.Context, key tool.IdempotencyKey, output tool.Output) (string, error) {
	a.key, a.output = key, output.Clone()
	return a.ref, a.err
}

func TestBoundedModelOutputKeepsAnExactArchive(t *testing.T) {
	text := strings.Repeat("報告 ", 2000)
	inner, err := tool.NewFunc(tool.FuncConfig{Name: "report", Effect: tool.EffectSafe}, func(context.Context, struct{}) (string, error) { return text, nil })
	if err != nil {
		t.Fatal(err)
	}
	saved := &archive{ref: "artifact:report"}
	wrapped, err := outputlimit.New(outputlimit.Config{Tool: inner, MaxBytes: 512, Store: saved})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := tool.Bind(wrapped)
	if err != nil {
		t.Fatal(err)
	}
	invocation, err := bound.Contract().Prepare(tool.Request{Name: "report", Arguments: "{}"}, tool.Admission{IdempotencyKey: "report-1"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := bound.Call(t.Context(), invocation)
	if err != nil {
		t.Fatal(err)
	}
	bounded, err := jsonv2.Marshal(result.Output)
	if err != nil || len(bounded) > 512 || !strings.Contains(string(bounded), "Full result: artifact:report") {
		t.Fatalf("unexpected model output %s, %v", bounded, err)
	}
	original, _ := saved.output.Text()
	if original != text || saved.key != "report-1" || wrapped.Definition().Effect != tool.EffectIdempotent {
		t.Fatalf("archive = %q, bytes=%d", saved.key, len(original))
	}
	saved.err = errors.New("archive unavailable")
	if _, err := bound.Call(t.Context(), invocation); err == nil {
		t.Fatal("archive failure appeared successful")
	} else if failure, known := tool.ClassifyFailure(err); !known || failure.Kind() != tool.FailureKindFailed {
		t.Fatalf("completed tool became uncertain after archive failure: %v", err)
	}
	saved.err = nil
	for _, ref := range []string{" ", strings.Repeat("a", 512)} {
		saved.ref = ref
		_, callErr := bound.Call(t.Context(), invocation)
		if failure, known := tool.ClassifyFailure(callErr); !known || failure.Kind() != tool.FailureKindFailed {
			t.Fatalf("invalid reference survived archiving: %v", callErr)
		}
	}
}

func TestSmallResultPreservesItsOutputWithoutArchiving(t *testing.T) {
	inner, err := tool.NewFunc(tool.FuncConfig{Name: "status", Effect: tool.EffectSafe}, func(context.Context, struct{}) (string, error) {
		return "ready", nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, configErr := outputlimit.New(outputlimit.Config{Tool: inner, MaxBytes: 255}); configErr == nil {
		t.Fatal("impossible output limit was accepted")
	}
	if _, configErr := outputlimit.New(outputlimit.Config{MaxBytes: 256}); configErr == nil {
		t.Fatal("missing tool was accepted")
	}
	if _, configErr := outputlimit.New(outputlimit.Config{Tool: inner, MaxBytes: 256, Store: (*archive)(nil)}); configErr == nil {
		t.Fatal("typed nil archive was accepted")
	}
	saved := &archive{err: errors.New("archive should not be called")}
	bounded, err := outputlimit.New(outputlimit.Config{Tool: inner, MaxBytes: 256, Store: saved})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := tool.Bind(bounded)
	if err != nil {
		t.Fatal(err)
	}
	invocation, err := binding.Contract().Prepare(tool.Request{Name: "status", Arguments: "{}"}, tool.Admission{IdempotencyKey: "status-1"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := binding.Call(t.Context(), invocation)
	if err != nil {
		t.Fatal(err)
	}
	text, _ := result.Output.Text()
	if text != "ready" || saved.key != "" {
		t.Fatalf("small result changed: %q, archive key=%q", text, saved.key)
	}
}

func TestBoundedDefinitionDoesNotPromiseTheOriginalDetails(t *testing.T) {
	inner, err := tool.NewFunc(tool.FuncConfig{Name: "count"}, func(context.Context, struct{}) (int, error) { return 1, nil })
	if err != nil {
		t.Fatal(err)
	}
	bounded, err := outputlimit.New(outputlimit.Config{Tool: inner, MaxBytes: 256})
	if err != nil {
		t.Fatal(err)
	}
	if !inner.Definition().OutputSchema.Valid() || bounded.Definition().OutputSchema.Valid() {
		t.Fatal("a result that may be clipped still declares the original schema")
	}
}

func TestLongErrorOutputRemainsADefiniteFailure(t *testing.T) {
	cause := errors.New("rejected")
	inner, err := tool.NewFunc(tool.FuncConfig{Name: "quote"}, func(context.Context, struct{}) (string, error) {
		failure, failureErr := tool.NewFailure(tool.FailureConfig{Kind: tool.FailureKindRejected, Cause: cause, Output: tool.NewTextOutput(strings.Repeat("over limit", 100))})
		if failureErr != nil {
			return "", failureErr
		}
		return "", failure
	})
	if err != nil {
		t.Fatal(err)
	}
	wrapped, err := outputlimit.New(outputlimit.Config{Tool: inner, MaxBytes: 256})
	if err != nil {
		t.Fatal(err)
	}
	binding, err := tool.Bind(wrapped)
	if err != nil {
		t.Fatal(err)
	}
	call, err := binding.Contract().Prepare(tool.Request{Name: "quote", Arguments: "{}"}, tool.Admission{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = binding.Call(t.Context(), call)
	failure, ok := tool.ClassifyFailure(err)
	if !ok || failure.Kind() != tool.FailureKindRejected || !errors.Is(failure.Cause(), cause) {
		t.Fatalf("lost rejection %v", err)
	}
	text, _ := failure.Output().Text()
	if !strings.Contains(text, "truncated") || len(text) > 256 {
		t.Fatalf("unexpected bounded error %q", text)
	}
}

func TestPreviewFitsTheLongestWholeTextPrefixOnTheWire(t *testing.T) {
	var ascii strings.Builder
	for r := rune(0); r < utf8.RuneSelf; r++ {
		ascii.WriteRune(r)
	}
	for name, sample := range map[string]string{
		"plain":   "a",
		"unicode": "记録😀\u2028\u2029",
		"escaped": "\n\t\x00\\\"<>&",
		"ascii":   ascii.String(),
	} {
		t.Run(name, func(t *testing.T) {
			body := strings.Repeat(sample, 600)
			original := tool.Output{
				Content: []content.Block{{Kind: content.Text, Text: "start "}, {Kind: content.Text, Text: body}},
				Details: []byte(`{"count":18446744073709551615}`),
			}
			wire, err := jsonv2.Marshal(original)
			if err != nil {
				t.Fatal(err)
			}
			inner, err := tool.NewFunc(tool.FuncConfig{Name: "report"}, func(context.Context, struct{}) (tool.Output, error) {
				return original, nil
			})
			if err != nil {
				t.Fatal(err)
			}
			for _, limit := range []int{256, 257, 258, 512, len(wire) - 1, len(wire)} {
				wrapper, wrapErr := outputlimit.New(outputlimit.Config{Tool: inner, MaxBytes: limit})
				if wrapErr != nil {
					t.Fatal(wrapErr)
				}
				bound, bindErr := tool.Bind(wrapper)
				if bindErr != nil {
					t.Fatal(bindErr)
				}
				call, prepareErr := bound.Contract().Prepare(tool.Request{Name: "report"}, tool.Admission{})
				if prepareErr != nil {
					t.Fatal(prepareErr)
				}
				result, callErr := bound.Call(t.Context(), call)
				if callErr != nil {
					t.Fatal(callErr)
				}
				actual, encodeErr := jsonv2.Marshal(result.Output)
				if encodeErr != nil || len(actual) > limit {
					t.Fatalf("encoded bytes=%d, limit=%d, error=%v", len(actual), limit, encodeErr)
				}
				if limit == len(wire) {
					if string(actual) != string(wire) {
						t.Fatal("exact fit changed the original output")
					}
					continue
				}
				text, ok := result.Output.Text()
				header := fmt.Sprintf("Tool result truncated (%d original bytes).\n", len(wire))
				preview, found := strings.CutPrefix(text, header)
				full := "start " + body
				if !ok || !found || !strings.HasPrefix(full, preview) || !utf8.ValidString(preview) {
					t.Fatalf("limit %d: invalid marker or preview", limit)
				}
				if len(preview) < len(full) {
					_, width := utf8.DecodeRuneInString(full[len(preview):])
					next, nextErr := jsonv2.Marshal(tool.NewTextOutput(header + full[:len(preview)+width]))
					if nextErr != nil || len(next) <= limit {
						t.Fatalf("limit %d: a longer prefix uses %d bytes, error=%v", limit, len(next), nextErr)
					}
				}
			}
		})
	}
}
