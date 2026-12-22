package interaction

import (
	"context"
	"errors"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/chatclient"
)

func TestTypedOutputBindsProgramAndPreparedRetries(t *testing.T) {
	type reply struct {
		Answer int `json:"answer"`
	}
	format := must(chatclient.JSONSchema[reply](chatclient.JSONSchemaConfig{Name: "answer"}))
	bound := func(r *chat.Request) bool {
		return r.Options.OutputFormat != nil && r.Options.OutputFormat.Name == "answer"
	}
	runtime := conformancetest.Runtime(t, run.Config{CheckpointInterval: 1})
	config := Config{
		Output: TypedOutput(format), Revision: "decoder", MaxModelCalls: run.NewQuota(2),
		ContextPolicy: func(r *chat.Request) ([]chat.Message, error) {
			if !bound(r) {
				return nil, errors.New("policy lost the program format")
			}
			return r.Messages, nil
		},
		ContextPreparer: ContextPreparerFunc(func(_ context.Context, invocation ContextInvocation) (PreparedContext, error) {
			request := invocation.Request()
			if !bound(request) {
				return PreparedContext{}, errors.New("preparation lost the program format")
			}
			request.Options.OutputFormat.Name = "changed"
			prepared := PreparedContext{Request: &Input{Messages: request.Messages, Options: chat.Options{Temperature: new(0.3)}}}
			sent, err := invocation.RequestFor(prepared)
			if err != nil || !bound(sent) || prepared.Request.Options.OutputFormat != nil {
				return PreparedContext{}, errors.New("projection lost or leaked the program format")
			}
			sent.Options.OutputFormat.Name = "changed"
			return prepared, nil
		}),
		Model: CallModel(chat.ModelFunc(func(ctx context.Context, r *chat.Request) (*chat.Response, error) {
			invocation, ok := ModelInvocationFromContext(ctx)
			if !ok || !bound(r) || r.Options.Temperature == nil || *r.Options.Temperature != 0.3 {
				return nil, errors.New("sent request lost its one-call options or program format")
			}
			r.Options.OutputFormat.Name = "changed"
			sent := invocation.Request()
			if !bound(sent) {
				return nil, errors.New("model changed the request the interaction sent")
			}
			sent.Options.OutputFormat.Name = "changed"
			if !bound(invocation.Request()) {
				return nil, errors.New("the invocation exposed its own request")
			}
			if invocation.Intent().Sequence == 1 {
				return finalResponse(`{"answer":false}`), nil
			}
			if r.Messages[len(r.Messages)-1].Text() != outputFormatFeedback {
				return nil, errors.New("missing format correction")
			}
			return finalResponse(`{"answer":42}`), nil
		})),
		CompletionValidator: func(c CompletionCandidate) (CompletionDecision, error) {
			working := c.WorkingContext()
			if !bound(working) || working.Options.Temperature != nil || c.Output().ModelResponse.Text() != `{"answer":42}` {
				return CompletionDecision{}, errors.New("business validator saw an invalid response or one-call options")
			}
			return AcceptCompletion(), nil
		},
	}
	program := compileTest(t, runtime, config)
	config.Output = TypedOutput(must(chatclient.JSONSchema[reply](chatclient.JSONSchemaConfig{Name: "other"})))
	if program.Ref() == compileTest(t, runtime, config).Ref() {
		t.Fatal("different output formats share a program identity")
	}
	h := startInteraction(t, runtime, program)
	output := awaitOutput(t, h)
	if output.ModelCalls != 2 || must(format.Decode(output.ModelResponse)).Answer != 42 {
		t.Fatalf("output: %+v", output)
	}
	history := must(runtime.History(t.Context(), h.ID()))
	if err := runtime.VerifyRecovery(t.Context(), program, history); err != nil {
		t.Fatal(err)
	}
}

func TestTypedOutputHasOneFormatOwner(t *testing.T) {
	format := chatclient.JSON[int]()
	config := Config{Name: "test.typed", Description: "Return an integer.", Revision: "v1", MaxModelCalls: run.NewQuota(1), Output: TypedOutput(format)}
	d := must(newDefinition(config))
	input := testInput()
	input.Options.OutputFormat = new(format.Contract())
	if _, err := d.Start(must(run.EncodePayload(input))); !errors.Is(err, ErrInvalidInput) {
		t.Errorf("input supplied a second format: %v", err)
	}
	request := modelRequest{sequence: 1, context: workingContext{Input: testInput()}}
	if _, err := (ContextInvocation{offered: &request, definition: d}).RequestFor(PreparedContext{Request: &input}); !errors.Is(err, ErrInvalidProtocol) {
		t.Errorf("prepared a second format: %v", err)
	}
	config.Output = OutputContract{}
	plain := must(newDefinition(config))
	if _, err := plain.Start(must(run.EncodePayload(input))); err != nil {
		t.Fatal(err)
	}
	if _, err := (ContextInvocation{offered: &request, definition: plain}).RequestFor(PreparedContext{Request: &input}); err != nil {
		t.Fatal(err)
	}
}

func TestTypedOutputRequiresBoundedVersionedDecoder(t *testing.T) {
	config := Config{Name: "test.typed", Description: "Return an integer.", MaxModelCalls: run.NewQuota(2), Output: TypedOutput(chatclient.JSON[int]())}
	if _, err := Compile(conformancetest.Build, config); !errors.Is(err, run.ErrInvalidProgram) {
		t.Errorf("unversioned decoder: %v", err)
	}
	config.Revision = "v1"
	config.MaxModelCalls = run.Quota{}
	if _, err := newDefinition(config); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("unbounded retries: %v", err)
	}
	config.MaxModelCalls = run.NewQuota(2)
	config.Output = TypedOutput(chatclient.Format[int]{})
	if _, err := newDefinition(config); !errors.Is(err, ErrInvalidConfig) {
		t.Errorf("zero format: %v", err)
	}
}

func TestTypedOutputCorrectsOnlyInvalidValues(t *testing.T) {
	output := TypedOutput(chatclient.JSON[int]())
	refusal := &chat.Response{Message: new(chat.NewAssistantMessage(chat.NewRefusalPart("declined"))), FinishReason: chat.FinishReasonStop}
	truncated := finalResponse("42")
	truncated.FinishReason = chat.FinishReasonLength
	for _, response := range []*chat.Response{refusal, truncated} {
		decision, err := output.decide(response)
		if _, ok := errors.AsType[*chatclient.OutputCompletionError](err); !ok || decision.Valid() {
			t.Errorf("retried terminal completion: %v %v", decision, err)
		}
	}
	if _, err := output.decide(nil); !errors.Is(err, ErrInvalidModelResponse) {
		t.Errorf("accepted direct tool output: %v", err)
	}
}
