package interaction

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/chatclient"
)

func TestTypedOutputCorrectsOneInvalidCompletion(t *testing.T) {
	type value struct {
		Answer int `json:"answer"`
	}
	format := mustValue(chatclient.JSONSchema[value](chatclient.JSONSchemaConfig{Name: "number"}))
	var calls int
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		calls++
		if request.Options.OutputFormat == nil || request.Options.OutputFormat.Name != "number" {
			return nil, errors.New("outgoing request lost the typed output format")
		}
		text := `{"answer":"wrong type"}`
		if calls == 2 {
			if !strings.Contains(request.Messages[len(request.Messages)-1].Text(), "output format") {
				return nil, errors.New("correction request lost its feedback")
			}
			text = `{"answer":42}`
		}
		message := chat.NewAssistantMessage(chat.NewTextPart(text))
		return chat.NewResponse(&chat.Output{Message: &message, FinishReason: chat.FinishReasonStop}, nil)
	})
	config, input, err := PrepareTypedOutput(Config{
		Name: "typed.example", Description: "Return a typed value.", Revision: "typed-v1", Model: CallModel(model), MaxModelCalls: run.NewQuota(2),
	}, testInput(), format)
	if err != nil {
		t.Fatal(err)
	}
	runtime := mustValue(run.New(t.Context(), run.Config{Build: "typed-test", Store: run.NewMemoryStore()}))
	t.Cleanup(func() { _ = runtime.Close(context.Background()) })
	program := mustValue(Compile(runtime.Compiler(), config))
	output := mustValue(runtime.Run(t.Context(), program, input))
	if got := mustValue(format.Decode(output.ModelResponse)); got.Answer != 42 || calls != 2 {
		t.Fatalf("typed output %+v after %d model calls", got, calls)
	}
}
