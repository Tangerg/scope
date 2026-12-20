package trajectory_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/eval/trajectory"
)

type weatherEvidence struct {
	fixtureWeatherTool
	output tool.Output
}

func (w weatherEvidence) Call(context.Context, tool.Invocation) (tool.Result, error) {
	return tool.Result{Output: w.output}, nil
}

func TestBehaviorDigestCanonicalizesNestedToolEvidence(t *testing.T) {
	digest := func(arguments, output string) (string, error) {
		model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
			if len(request.Messages) > 1 {
				return completedResponse("done", nil), nil
			}
			message := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "weather", Name: "weather", Arguments: arguments}))
			return &chat.Response{Message: &message, FinishReason: chat.FinishReasonToolCalls}, nil
		})
		result, err := tool.NewJSONOutput([]byte(output))
		if err != nil {
			t.Fatal(err)
		}
		handle, runtime, _ := startInteraction(t, model, []tool.Tool{weatherEvidence{output: result}}, run.NewMemoryStore())
		if _, awaitErr := handle.Await(t.Context()); awaitErr != nil {
			t.Fatal(awaitErr)
		}
		actual := captureInteraction(t, runtime, handle.ID())
		return actual.BehaviorDigest(semanticInteractionOutput)
	}
	const args = `{"city":"Paris"}`
	const original = `{"z":[{"b":9007199254740993,"a":1e400}],"a":"<hot>"}`
	first, err := digest(args, original)
	if err != nil {
		t.Fatal(err)
	}
	second, err := digest(` { "city": "P\u0061ris" } `, `{"a":"\u003chot\u003e","z":[{"a":1e400,"b":9007199254740993}]}`)
	if err != nil || first != second {
		t.Fatalf("equivalent tool evidence changed behavior: %s %s %v", first, second, err)
	}
	changed, err := digest(args, `{"z":[{"b":9007199254740992,"a":1e400}],"a":"<hot>"}`)
	if err != nil || first == changed {
		t.Fatalf("distinct tool evidence collapsed: %s %s %v", first, changed, err)
	}
	if _, err := digest(`{"city":"Paris","city":"Rome"}`, original); !errors.Is(err, trajectory.ErrInvalidTrajectory) {
		t.Fatalf("ambiguous model arguments became comparable: %v", err)
	}
}

func TestBehaviorDigestCanonicalizesHostOutput(t *testing.T) {
	recorded := runTrajectory(t)
	const canonical = `{"label":"<value>","nested":{"a":1,"b":2},"number":9007199254740993,"values":[1,2]}`
	baseline, err := recorded.BehaviorDigest(func(run.Payload) (json.RawMessage, error) {
		return json.RawMessage(canonical), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{
		` { "number":9007199254740993, "values":[1,2], "nested":{"b":2,"a":1}, "label":"\u003cvalue\u003e" } `,
		canonical,
	} {
		owned := json.RawMessage(raw)
		before := bytes.Clone(owned)
		digest, err := recorded.BehaviorDigest(func(run.Payload) (json.RawMessage, error) { return owned, nil })
		if err != nil || digest != baseline {
			t.Errorf("BehaviorDigest(%s) = %s, %v; want %s", raw, digest, err, baseline)
		}
		if !bytes.Equal(owned, before) {
			t.Errorf("BehaviorDigest mutated projection from %s to %s", before, owned)
		}
	}
	for _, changed := range []string{
		`{"label":"<value>","nested":{"a":1,"b":2},"number":9007199254740992,"values":[1,2]}`,
		`{"label":"<value>","nested":{"a":1,"b":2},"number":9007199254740993,"values":[2,1]}`,
	} {
		digest, err := recorded.BehaviorDigest(func(run.Payload) (json.RawMessage, error) { return json.RawMessage(changed), nil })
		if err != nil {
			t.Fatal(err)
		}
		if digest == baseline {
			t.Errorf("BehaviorDigest ignored semantic output change: %s", changed)
		}
	}
}
