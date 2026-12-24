package providerconformance_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/openai"
)

const (
	refusedLevel = `{"error":{"message":"Unsupported value: 'new-level'.","type":"invalid_request_error","param":"reasoning_effort","code":"unsupported_value"}}`
	overloaded   = `{"error":{"message":"Overloaded.","type":"server_error","param":null,"code":null}}`
	halfAnswer   = "data: {\"id\":\"m\",\"model\":\"gpt\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"half\"}}]}\n\n"
	wholeAnswer  = "data: {\"id\":\"m\",\"model\":\"gpt\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"whole\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
)

type providerAnswer struct {
	status int
	body   string
	cut    bool
}

func (p providerAnswer) ServeHTTP(writer http.ResponseWriter, _ *http.Request) {
	if p.status == 0 {
		panic(http.ErrAbortHandler)
	}
	writer.Header().Set("Content-Type", "application/json")
	if p.status == http.StatusOK {
		writer.Header().Set("Content-Type", "text/event-stream")
	}
	writer.Header().Set("Retry-After-Ms", "1")
	writer.WriteHeader(p.status)
	_, _ = io.WriteString(writer, p.body)
	if p.cut {
		_ = http.NewResponseController(writer).Flush()
		panic(http.ErrAbortHandler)
	}
}

func TestProviderAnswerDecidesHowAnInteractionEnds(t *testing.T) {
	refused, busy, lost := providerAnswer{status: http.StatusBadRequest, body: refusedLevel}, providerAnswer{status: http.StatusServiceUnavailable, body: overloaded}, providerAnswer{}
	for _, test := range []struct {
		name    string
		answers []providerAnswer
		want    run.Status
	}{
		{name: "accepted", answers: []providerAnswer{{status: http.StatusOK, body: wholeAnswer}}, want: run.StatusCompleted},
		{name: "accepted after a refusal", answers: []providerAnswer{busy, {status: http.StatusOK, body: wholeAnswer}}, want: run.StatusCompleted},
		{name: "accepted after a lost connection", answers: []providerAnswer{lost, {status: http.StatusOK, body: wholeAnswer}}, want: run.StatusCompleted},
		{name: "refused", answers: []providerAnswer{refused}, want: run.StatusFailed},
		{name: "refused twice", answers: []providerAnswer{busy, refused}, want: run.StatusFailed},
		{name: "refused with a broken body", answers: []providerAnswer{{status: http.StatusBadRequest, body: refusedLevel[:20], cut: true}}, want: run.StatusFailed},
		{name: "error in the stream", answers: []providerAnswer{{status: http.StatusOK, body: halfAnswer + "data: " + overloaded + "\n\n"}}, want: run.StatusFailed},
		{name: "no connection", want: run.StatusFailed},
		{name: "lost connection", answers: []providerAnswer{lost}, want: run.StatusWaiting},
		{name: "refused after a lost connection", answers: []providerAnswer{lost, refused}, want: run.StatusWaiting},
		{name: "lost connection after a refusal", answers: []providerAnswer{busy, lost}, want: run.StatusWaiting},
		{name: "broken stream", answers: []providerAnswer{{status: http.StatusOK, body: halfAnswer, cut: true}}, want: run.StatusWaiting},
	} {
		for _, source := range []string{"call", "stream"} {
			t.Run(test.name+"/"+source, func(t *testing.T) {
				t.Parallel()
				var requests atomic.Int32
				server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
					body, err := io.ReadAll(request.Body)
					if err != nil || !strings.Contains(string(body), `"reasoning_effort":"new-level"`) {
						t.Errorf("request %s: %v", body, err)
					}
					attempt := int(requests.Add(1))
					if attempt > len(test.answers) {
						t.Errorf("request %d was not expected", attempt)
						return
					}
					test.answers[attempt-1].ServeHTTP(writer, request)
				}))
				t.Cleanup(server.Close)
				if len(test.answers) == 0 {
					server.Close()
				}
				model, err := openai.NewChatCompletions(t.Context(), openai.ChatModelConfig{
					APIKey: "test", BaseURL: server.URL, HTTPClient: server.Client(), MaxRetries: new(max(len(test.answers)-1, 0)),
					DefaultOptions: chat.Options{Model: "gpt", ReasoningEffort: "new-level"},
				})
				if err != nil {
					t.Fatal(err)
				}
				calls := interaction.CallModel(model)
				if source == "stream" {
					calls = interaction.StreamModel(interaction.StreamModelConfig{Streamer: model})
				}
				program, handle, process := settledInteraction(t, interaction.Config{Model: calls})
				if process.Status != test.want || int(requests.Load()) != len(test.answers) {
					t.Fatalf("the Interaction is %s after %d requests, want %s after %d: %v", process.Status, requests.Load(), test.want, len(test.answers), process.Termination)
				}
				if test.want != run.StatusWaiting {
					if len(process.PendingEffects) != 0 {
						t.Fatalf("a %s Interaction left %+v", process.Status, process.PendingEffects)
					}
					return
				}
				message := chat.NewAssistantMessage(chat.NewTextPart("found by the Host"))
				outcome, err := interaction.SettleModelResult(program, process.PendingEffects[0].Request, &chat.Response{Message: &message, FinishReason: chat.FinishReasonStop})
				if err != nil {
					t.Fatal(err)
				}
				if err = handle.ResolveUnknownEffect(t.Context(), process.PendingEffects[0].Request.ID(), outcome); err != nil {
					t.Fatal(err)
				}
				result, err := handle.Await(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				if output, err := result.Output(); err != nil || output.ModelResponse.Text() != "found by the Host" {
					t.Fatalf("the Interaction ended with %v, %v", output, err)
				}
			})
		}
	}
}

func TestAnswerToAnInputCountDecidesHowAnInteractionEnds(t *testing.T) {
	for _, test := range []struct {
		name   string
		answer providerAnswer
		want   run.Status
	}{
		{name: "refused", answer: providerAnswer{status: http.StatusBadRequest, body: refusedLevel}, want: run.StatusFailed},
		{name: "lost connection", want: run.StatusWaiting},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
				if !strings.HasSuffix(request.URL.Path, "/input_tokens") {
					t.Errorf("request to %s before the count", request.URL.Path)
				}
				test.answer.ServeHTTP(writer, request)
			}))
			t.Cleanup(server.Close)
			model, err := openai.NewResponses(t.Context(), openai.ChatModelConfig{
				APIKey: "test", BaseURL: server.URL, HTTPClient: server.Client(), MaxRetries: new(0),
				DefaultOptions: chat.Options{Model: "gpt", ReasoningEffort: "new-level"},
			})
			if err != nil {
				t.Fatal(err)
			}
			budget, err := chat.NewRequestBudget(chat.RequestBudgetConfig{Counter: model, ContextTokens: 100, OutputReserve: 10})
			if err != nil {
				t.Fatal(err)
			}
			preparer, err := interaction.NewBudgetedPreparer(interaction.BudgetedPreparerConfig{Budget: budget})
			if err != nil {
				t.Fatal(err)
			}
			_, _, process := settledInteraction(t, interaction.Config{Model: interaction.CallModel(model), ContextPreparer: preparer})
			if process.Status != test.want || (len(process.PendingEffects) != 0) != (test.want == run.StatusWaiting) {
				t.Fatalf("the Interaction is %s with %d pending Effects, want %s: %v", process.Status, len(process.PendingEffects), test.want, process.Termination)
			}
		})
	}
}

func settledInteraction(t *testing.T, config interaction.Config) (run.Program[interaction.Input, interaction.Output], *run.Handle[interaction.Output], run.ProcessInspection) {
	t.Helper()
	runtime, err := run.New(t.Context(), run.Config{Build: "providerconformance", Store: run.NewMemoryStore()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := runtime.Close(context.WithoutCancel(t.Context())); closeErr != nil {
			t.Error(closeErr)
		}
	})
	config.Name, config.Description = "providerconformance.answer", "Answer once."
	program, err := interaction.Compile(runtime.Build(), config)
	if err != nil {
		t.Fatal(err)
	}
	handle, err := runtime.Start(t.Context(), program, run.StartRequest[interaction.Input]{
		ID:    run.StartID{Scope: "providerconformance", Key: "answer"},
		Input: interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart("hello"))}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for view, err := range runtime.Watch(t.Context(), handle.ID()) {
		if err != nil {
			t.Fatal(err)
		}
		process, _ := view.Process(handle.ID())
		if !process.FinishedAt.IsZero() || slices.ContainsFunc(process.PendingEffects, func(effect run.PendingEffect) bool {
			return effect.Outcome.Status() == run.SettlementStatusUnknown
		}) {
			return program, handle, process
		}
	}
	t.Fatal("the Interaction stopped without an outcome")
	return program, handle, run.ProcessInspection{}
}
