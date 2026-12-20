package chatmodel_test

import (
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/decision/chatmodel"
	"github.com/Tangerg/scope/core/invocation"
)

func questions(t *testing.T) decision.Request {
	t.Helper()
	request, err := decision.NewRequest(jsontext.Value(`{"ticket":"refund"}`), []decision.Question{
		{Name: "urgent", Instructions: "Is the ticket urgent?", Predicate: &decision.PredicateQuestion{}},
		{Name: "queue", Choice: &decision.ChoiceQuestion{Options: map[string]string{"billing": "Charges"}}},
		{Name: "severity", Score: &decision.ScoreQuestion{Levels: []string{"low", "high"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return request
}

func TestGeneratedJudgmentPreservesRubricAndReportedUsage(t *testing.T) {
	model, err := chatmodel.New(chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		var prompt map[string]jsontext.Value
		if err := jsonv2.Unmarshal([]byte(request.Messages[1].Text()), &prompt); err != nil {
			t.Fatal(err)
		}
		if request.Options.Model != "chosen" || request.Options.OutputFormat == nil || request.Options.OutputFormat.Name != "decision_answers" ||
			len(prompt) != 2 || string(prompt["input"]) != `{"ticket":"refund"}` || !strings.Contains(string(prompt["questions"]), `"billing":"Charges"`) {
			t.Fatal("missing requested model, format or rubric")
		}
		msg := chat.NewAssistantMessage(chat.NewTextPart(`{"answers":[{"name":"urgent","predicate":0,"choice":null,"score":null,"refusal":null},{"name":"queue","choice":"billing","predicate":null,"score":null,"refusal":null},{"name":"severity","score":0.5,"predicate":null,"choice":null,"refusal":null}]}`))
		return chat.NewResponse(&chat.Output{Message: &msg, FinishReason: chat.FinishReasonStop},
			&chat.ResponseMetadata{ID: "answer", Model: "actual", Usage: &chat.Usage{InputTokens: 7}})
	}))
	if err != nil {
		t.Fatal(err)
	}
	request := questions(t)
	request.Options.Model = "chosen"
	response, err := model.Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if *response.First().Predicate != 0 || response.Answers[1].Choice.Option != "billing" || response.Answers[1].Choice.Confidence != nil ||
		*response.Answers[2].Score.Value != 0.5 || response.Answers[2].Score.Probabilities != nil || response.Metadata.ID != "answer" ||
		response.Metadata.Model != "actual" || *response.Metadata.Usage.InputTokens != 7 || string(response.Metadata.Extra.Raw(chatmodel.SourceMetadataKey)) != `"chat"` {
		t.Fatalf("incorrect generated evidence: %+v", response)
	}
}

func TestWholeCallRefusalAndInvalidOutputRemainDistinct(t *testing.T) {
	request := questions(t)
	for _, trial := range []struct {
		reason  chat.FinishReason
		content chat.Part
		refused bool
	}{
		{chat.FinishReasonRefusal, chat.NewRefusalPart("cannot assess"), true},
		{chat.FinishReasonStop, chat.NewRefusalPart("cannot assess"), true},
		{chat.FinishReasonContentFilter, chat.NewTextPart("filtered"), true},
		{chat.FinishReasonLength, chat.NewTextPart("{"), false},
		{chat.FinishReasonStop, chat.NewTextPart(`{"answers":[{"name":"urgent","predicate":1,"choice":null,"score":null,"refusal":null}]}`), false},
		{chat.FinishReasonStop, chat.NewTextPart(`{"answers":[{"name":"urgent","predicate":0,"confidence":0.99,"choice":null,"score":null,"refusal":null}]}`), false},
	} {
		model, err := chatmodel.New(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			msg := chat.NewAssistantMessage(trial.content)
			return chat.NewResponse(&chat.Output{Message: &msg, FinishReason: trial.reason}, nil)
		}))
		if err != nil {
			t.Fatal(err)
		}
		resp, err := model.Call(t.Context(), request)
		if trial.refused {
			if err != nil || len(resp.Answers) != request.QuestionCount() || resp.First().Refusal == nil || resp.Metadata.Usage != nil {
				t.Fatalf("%s: %+v, %v", trial.reason, resp, err)
			}
		} else if resp != nil || !errors.Is(err, decision.ErrInvalidResponse) || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
			t.Fatalf("%s: %v", trial.reason, err)
		}
	}
}

func TestGeneratedJudgmentAdmissionDoesNotDispatch(t *testing.T) {
	if model, err := chatmodel.New(nil); model != nil || !errors.Is(err, decision.ErrInvalidOptions) {
		t.Fatal(model, err)
	}
	model, err := chatmodel.New(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		t.Fatal("unexpected dispatch")
		return nil, nil
	}))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = model.Call(ctx, questions(t)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = model.Call(t.Context(), decision.Request{}); !errors.Is(err, decision.ErrInvalidRequest) {
		t.Fatal(err)
	}
	if _, err = new(chatmodel.Model).Call(t.Context(), questions(t)); !errors.Is(err, decision.ErrInvalidOptions) {
		t.Fatal(err)
	}
}

func TestProviderFailureKeepsItsExecutionEvidence(t *testing.T) {
	failure := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("binding rejected schema")}
	model, err := chatmodel.New(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return nil, failure
	}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = model.Call(t.Context(), questions(t)); !errors.Is(err, failure) || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted {
		t.Fatal(err)
	}
}

func TestPostprocessingFailureRetainsDecodableAnswerAndUsage(t *testing.T) {
	failure := &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("generation receipt could not be delivered")}
	request, err := decision.NewRequest(jsontext.Value(`"ticket"`), []decision.Question{questions(t).Question(0)})
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{
		`{"answers":[{"name":"urgent","predicate":0.9,"choice":null,"score":null,"refusal":null}]}`,
		"malformed",
	} {
		model, err := chatmodel.New(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			msg := chat.NewAssistantMessage(chat.NewTextPart(body))
			return &chat.Response{Output: &chat.Output{Message: &msg, FinishReason: chat.FinishReasonStop},
				Metadata: &chat.ResponseMetadata{Usage: &chat.Usage{InputTokens: 11}}}, failure
		}))
		if err != nil {
			t.Fatal(err)
		}
		response, err := model.Call(t.Context(), request)
		if !errors.Is(err, failure) || invocation.ClassifyFailure(err) != invocation.FailureUnknown {
			t.Fatalf("lost postprocessing evidence: %v", err)
		}
		if body == "malformed" {
			if response != nil || !errors.Is(err, decision.ErrInvalidResponse) {
				t.Fatalf("invalid output: %+v, %v", response, err)
			}
		} else if err := response.ValidateFor(request); err != nil || *response.First().Predicate != 0.9 || *response.Metadata.Usage.InputTokens != 11 {
			t.Fatalf("lost completed judgment: %+v, %v", response, err)
		}
	}
}

func Example() {
	reply := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		msg := chat.NewAssistantMessage(chat.NewTextPart(`{"answers":[{"name":"urgent","refusal":"missing text","predicate":null,"choice":null,"score":null}]}`))
		return chat.NewResponse(&chat.Output{Message: &msg, FinishReason: chat.FinishReasonStop}, nil)
	})
	model, err := chatmodel.New(reply)
	if err != nil {
		panic(err)
	}
	request, err := decision.NewRequest(jsontext.Value(`{}`), []decision.Question{{
		Name: "urgent", Instructions: "Is the ticket urgent?", Predicate: &decision.PredicateQuestion{},
	}})
	if err != nil {
		panic(err)
	}
	response, err := model.Call(context.Background(), request)
	if err != nil {
		panic(err)
	}
	fmt.Println(response.First().Refusal.Reason, string(response.Metadata.Extra.Raw(chatmodel.SourceMetadataKey)))
	// Output: missing text "chat"
}
