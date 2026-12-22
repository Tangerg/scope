package decision_test

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"reflect"
	"testing"

	"github.com/Tangerg/scope/core/decision"
)

func decisionQuestions() []decision.Question {
	return []decision.Question{
		{Name: "billing", Instructions: "Does it concern billing?", Predicate: &decision.PredicateQuestion{}},
		{Name: "route", Choice: &decision.ChoiceQuestion{Options: map[string]string{"billing": "Money", "support": "Other"}}},
		{Name: "urgency", Score: &decision.ScoreQuestion{Levels: []string{"later", "today", "now"}}},
	}
}

func decisionRequest() decision.Request {
	request, err := decision.NewRequest(jsontext.Value(`{"ticket":"I was charged twice","amount":9007199254740993}`), decisionQuestions())
	if err != nil {
		panic(err)
	}
	return request
}

func decisionResponse() decision.Response {
	return decision.Response{Answers: []decision.Answer{
		{Name: "billing", Predicate: new(decision.Probability(0))},
		{Name: "route", Choice: &decision.ChoiceAnswer{Option: "billing", Confidence: new(decision.Probability(0.7)), Probabilities: map[string]decision.Probability{"billing": 0.9}}},
		{Name: "urgency", Score: &decision.ScoreAnswer{Value: new(1.5), Probabilities: map[int]decision.Probability{1: 0.5, 2: 0.5}}},
	}, Metadata: &decision.ResponseMetadata{Model: "decision-test", Usage: &decision.Usage{InputTokens: new(int64(0))}}}
}

func TestDecisionRequestResponseRoundTrip(t *testing.T) {
	request, response := decisionRequest(), decisionResponse()
	request.Options.Model = "decision-test"
	if err := response.Metadata.Extra.Set("test/request_id", "id"); err != nil {
		t.Fatal(err)
	}
	decode := func(input, output any) {
		t.Helper()
		wire, err := jsonv2.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		if err := jsonv2.Unmarshal(wire, output); err != nil {
			t.Fatal(err)
		}
	}
	var decodedRequest decision.Request
	var decodedResponse decision.Response
	decode(request, &decodedRequest)
	decode(response, &decodedResponse)
	if err := decodedResponse.ValidateFor(decodedRequest); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(&decodedRequest, &request) || !reflect.DeepEqual(&decodedResponse, &response) {
		t.Fatalf("round trip changed request or response: %+v, %+v", decodedRequest, decodedResponse)
	}
	response.Answers[1] = decision.Answer{Name: "route", Refusal: &decision.Refusal{Reason: "withheld"}}
	if err := response.ValidateFor(request); err != nil {
		t.Fatalf("refusal: %v", err)
	}
}

func TestDecisionNewRequestSnapshotsEveryQuestion(t *testing.T) {
	input := jsontext.Value(`{"a":1}`)
	questions := decisionQuestions()
	request, err := decision.NewRequest(input, questions)
	if err != nil {
		t.Fatal(err)
	}
	input[0] = '['
	questions[0].Name = "changed"
	questions[0].Predicate.Yes = "changed"
	questions[1].Choice.Options["billing"] = "changed"
	questions[2].Score.Levels[0] = "changed"
	other := request
	other.Options.Model = "different"
	other.Input()[0] = '['
	other.Question(0).Predicate.Yes = "changed"
	other.Question(1).Choice.Options["billing"] = "changed"
	other.Question(2).Score.Levels[0] = "changed"
	if request.Options.Model != "" || string(request.Input()) != `{"a":1}` || request.QuestionCount() != 3 {
		t.Fatal("request snapshot shares mutable state")
	}
	for i, want := range decisionQuestions() {
		if got := request.Question(i); !reflect.DeepEqual(got, want) {
			t.Fatalf("question %d escaped: %+v", i, got)
		}
	}
}

func TestDecisionConstructorsRejectInvalidValues(t *testing.T) {
	if got, err := decision.NewRequest(jsontext.Value(`"ticket"`), nil); got.QuestionCount() != 0 || !errors.Is(err, decision.ErrInvalidRequest) {
		t.Fatalf("empty questions: %v, %v", got, err)
	}
	fixture := decisionResponse()
	fixture.Answers[1].Name = fixture.Answers[0].Name
	if got, err := decision.NewResponse(fixture.Answers, fixture.Metadata); got != nil || !errors.Is(err, decision.ErrInvalidResponse) {
		t.Fatalf("duplicate answers: %v, %v", got, err)
	}
}

func TestDecisionResponseOwnsAnswerOrder(t *testing.T) {
	fixture := decisionResponse()
	response, err := decision.NewResponse(fixture.Answers, fixture.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	fixture.Answers[0] = fixture.Answers[1]
	if response.First().Name != "billing" || (*decision.Response)(nil).First() != nil || (&decision.Response{}).First() != nil {
		t.Fatal("first answer does not reflect the constructed response")
	}
}

func TestDecisionRejectsInvalidResponseIdentity(t *testing.T) {
	response := decisionResponse()
	response.Metadata.ID = " ambiguous"
	if err := response.Validate(); !errors.Is(err, decision.ErrInvalidResponse) {
		t.Fatal(err)
	}
}

func TestDecisionRequestRejectsInvalidStateAndQuestions(t *testing.T) {
	for _, input := range []string{"", `null`, `true`, `4`, `{"n":1,"n":2}`, `[1`, `"\ud800"`} {
		t.Run(input, func(t *testing.T) {
			if _, err := decision.NewRequest(jsontext.Value(input), decisionQuestions()); !errors.Is(err, decision.ErrInvalidRequest) {
				t.Fatalf("invalid input admitted: %v", err)
			}
		})
	}
	for _, question := range []decision.Question{
		{Name: " q", Predicate: &decision.PredicateQuestion{Yes: "yes"}},
		{Name: "q", Instructions: string([]byte{0xff}), Predicate: &decision.PredicateQuestion{}},
		{Name: "q"},
		{Name: "q", Predicate: &decision.PredicateQuestion{}, Choice: &decision.ChoiceQuestion{}},
		{Name: "q", Predicate: &decision.PredicateQuestion{}},
		{Name: "q", Predicate: &decision.PredicateQuestion{Yes: string([]byte{0xff})}},
		{Name: "q", Choice: &decision.ChoiceQuestion{}},
		{Name: "q", Choice: &decision.ChoiceQuestion{Options: map[string]string{"": "missing label"}}},
		{Name: "q", Score: &decision.ScoreQuestion{}},
		{Name: "q", Score: &decision.ScoreQuestion{Levels: []string{string([]byte{0xff})}}},
	} {
		if _, err := decision.NewRequest(jsontext.Value(`{}`), []decision.Question{question}); !errors.Is(err, decision.ErrInvalidRequest) {
			t.Fatalf("invalid question admitted: %+v, %v", question, err)
		}
		if _, err := jsonv2.Marshal(question); !errors.Is(err, decision.ErrInvalidRequest) {
			t.Fatalf("invalid question encoded: %+v, %v", question, err)
		}
	}
	questions := decisionQuestions()
	questions[1].Name = questions[0].Name
	if _, err := decision.NewRequest(jsontext.Value(`{}`), questions); !errors.Is(err, decision.ErrInvalidRequest) {
		t.Fatalf("duplicate name: %v", err)
	}
	var empty decision.Request
	if err := empty.Validate(); !errors.Is(err, decision.ErrInvalidRequest) {
		t.Fatalf("missing questions: %v", err)
	}
	if _, err := jsonv2.Marshal(empty); !errors.Is(err, decision.ErrInvalidRequest) {
		t.Fatalf("zero request encoded: %v", err)
	}
	request := decisionRequest()
	request.Options.Model = " whitespace"
	if err := request.Validate(); !errors.Is(err, decision.ErrInvalidOptions) || !errors.Is(err, decision.ErrInvalidRequest) {
		t.Fatalf("invalid options: %v", err)
	}
}

func TestDecisionResponseRejectsInvalidCorrelation(t *testing.T) {
	request := decisionRequest()
	for _, mutate := range []func(*decision.Response){
		func(resp *decision.Response) { resp.Answers = resp.Answers[:2] },
		func(resp *decision.Response) { resp.Answers[1].Name = "billing" },
		func(resp *decision.Response) { resp.Answers[0].Refusal = &decision.Refusal{} },
		func(resp *decision.Response) { resp.Answers[0].Predicate = new(decision.Probability(math.NaN())) },
		func(resp *decision.Response) { resp.Answers[2].Score.Value = nil },
		func(resp *decision.Response) { resp.Metadata.Usage.InputTokens = new(int64(-1)) },
		func(resp *decision.Response) { resp.Answers[1], resp.Answers[2] = resp.Answers[2], resp.Answers[1] },
		func(resp *decision.Response) { resp.Answers[1].Choice.Option = "missing" },
		func(resp *decision.Response) { resp.Answers[1].Choice.Probabilities["missing"] = 0 },
		func(resp *decision.Response) { resp.Answers[2].Score.Probabilities[3] = 0 },
		func(resp *decision.Response) { *resp.Answers[2].Score.Value = 3 },
		func(resp *decision.Response) {
			resp.Answers[1].Choice, resp.Answers[1].Predicate = nil, new(decision.Probability(0))
		},
	} {
		response := decisionResponse()
		mutate(&response)
		if err := response.ValidateFor(request); !errors.Is(err, decision.ErrInvalidResponse) {
			t.Fatalf("invalid response admitted: %+v, %v", response, err)
		}
	}
	response := decisionResponse()
	if err := response.ValidateFor(decision.Request{}); !errors.Is(err, decision.ErrInvalidRequest) {
		t.Fatalf("missing request: %v", err)
	}
	if err := (*decision.Response)(nil).Validate(); !errors.Is(err, decision.ErrInvalidResponse) {
		t.Fatalf("missing response: %v", err)
	}
	if err := (*decision.Response)(nil).ValidateFor(request); !errors.Is(err, decision.ErrInvalidResponse) {
		t.Fatalf("missing correlated response: %v", err)
	}
}

func TestDecisionAdmissionRejectsInvalidAnswersAndUsage(t *testing.T) {
	for _, answer := range []decision.Answer{
		{},
		{Name: "q"},
		{Name: "q", Predicate: new(decision.Probability(math.NaN()))},
		{Name: "q", Choice: &decision.ChoiceAnswer{Option: ""}},
		{Name: "q", Choice: &decision.ChoiceAnswer{Option: "x", Probabilities: map[string]decision.Probability{"": 0.3}}},
		{Name: "q", Choice: &decision.ChoiceAnswer{Option: "x", Confidence: new(decision.Probability(-1))}},
		{Name: "q", Choice: &decision.ChoiceAnswer{Option: "x", Probabilities: map[string]decision.Probability{"x": 1.1}}},
		{Name: "q", Score: &decision.ScoreAnswer{}},
		{Name: "q", Score: &decision.ScoreAnswer{Value: new(math.Inf(1))}},
		{Name: "q", Score: &decision.ScoreAnswer{Value: new(0.0), Probabilities: map[int]decision.Probability{-1: 0}}},
		{Name: "q", Refusal: &decision.Refusal{Reason: string([]byte{0xff})}},
	} {
		if _, err := jsonv2.Marshal(answer); !errors.Is(err, decision.ErrInvalidResponse) {
			t.Fatalf("invalid answer admitted: %+v, %v", answer, err)
		}
	}
	for _, meta := range []decision.ResponseMetadata{
		{Model: " between "},
		{Usage: &decision.Usage{InputTokens: new(int64(math.MaxInt64)), OutputTokens: new(int64(1))}},
		{Usage: &decision.Usage{}},
		{Usage: &decision.Usage{OutputTokens: new(int64(-1))}},
	} {
		response := decisionResponse()
		response.Metadata = &meta
		if _, err := jsonv2.Marshal(response); !errors.Is(err, decision.ErrInvalidResponse) {
			t.Fatalf("invalid metadata admitted: %+v, %v", meta, err)
		}
		if _, err := jsonv2.Marshal(meta); !errors.Is(err, decision.ErrInvalidResponse) {
			t.Fatalf("invalid metadata admitted alone: %+v, %v", meta, err)
		}
	}
	if _, err := jsonv2.Marshal(decision.Usage{}); !errors.Is(err, decision.ErrInvalidResponse) {
		t.Fatalf("invalid usage admitted: %v", err)
	}
	if _, err := jsonv2.Marshal(decision.Probability(2)); !errors.Is(err, decision.ErrInvalidResponse) {
		t.Fatalf("invalid probability admitted: %v", err)
	}
}

func TestDecisionWireRejectsMissingNumbersUnknownMembersAndDuplicateNames(t *testing.T) {
	for _, wire := range []string{
		`{"answers":[{"name":"q","predicate":null}]}`,
		`{"answers":[{"name":"q","predicate":1.1}]}`,
		`{"answers":[{"name":"q","predicate":"0"}]}`,
		`{"answers":[{"name":"q","predicate":0,"refusal":{}}]}`,
		`{"answers":[{"name":"q","choice":{"option":"a","probabilities":{"a":null}}}]}`,
		`{"answers":[{"name":"q","score":{"value":null}}]}`,
		`{"answers":[{"name":"q","score":{"value":0,"invented":true}}]}`,
		`{"answers":[{"name":"q","predicate":0}],"metadata":{"usage":{"input_tokens":null}}}`,
		`{"answers":[{"name":"q","predicate":0,"predicate":1}]}`,
	} {
		existing, response := decisionResponse(), decisionResponse()
		if err := jsonv2.Unmarshal([]byte(wire), &response); !errors.Is(err, decision.ErrInvalidResponse) || !reflect.DeepEqual(response, existing) {
			t.Fatalf("invalid wire changed the destination: %s, %v", wire, err)
		}
	}
	for _, wire := range []string{
		`{"input":"text","questions":[{"name":"q","predicate":{"unknown":false}}]}`,
		`{"input":"text","questions":[{"name":"q","predicate":{}}]}`,
		`{"input":"text","questions":[{"name":"q","predicate":{"yes":"yes"}},{"name":"q","score":{"levels":["0"]}}]}`,
		`{"input":false,"questions":[{"name":"q","predicate":{"yes":"yes"}}]}`,
		`{"input":"text","questions":[{"name":"q","predicate":{"yes":"yes"}}],"options":{"model":" bad"}}`,
	} {
		request := decisionRequest()
		if err := jsonv2.Unmarshal([]byte(wire), &request); !errors.Is(err, decision.ErrInvalidRequest) || !reflect.DeepEqual(request, decisionRequest()) {
			t.Fatalf("invalid request changed the destination: %s, %v", wire, err)
		}
	}
}

func TestDecisionOptionsResolve(t *testing.T) {
	defaults := decision.Options{Model: "default"}
	for override, want := range map[decision.Options]string{{}: "default", {Model: "chosen"}: "chosen"} {
		got, err := resolve(defaults, override)
		if err != nil || got.Model != want {
			t.Fatalf("resolve %+v = %+v, %v", override, got, err)
		}
	}
	if _, err := resolve(decision.Options{}, decision.Options{}); !errors.Is(err, decision.ErrInvalidOptions) {
		t.Fatalf("missing model: %v", err)
	}
	if _, err := resolve(defaults, decision.Options{Model: " wrong"}); !errors.Is(err, decision.ErrInvalidOptions) {
		t.Fatalf("invalid model: %v", err)
	}
	if _, err := jsonv2.Marshal(decision.Options{Model: " wrong"}); !errors.Is(err, decision.ErrInvalidOptions) {
		t.Fatalf("invalid options wire: %v", err)
	}
}

func TestDecisionRequestRequiresAnObjectForOptions(t *testing.T) {
	req := decisionRequest()
	req.Options.Model = "prior"
	err := jsonv2.Unmarshal([]byte(`{"input":"test","questions":[{"name":"q","predicate":{"yes":"ok"}}],"options":null}`), &req)
	if !errors.Is(err, decision.ErrInvalidRequest) || !errors.Is(err, decision.ErrInvalidOptions) || req.Options.Model != "prior" {
		t.Fatalf("null options replaced the prior override: %+v, %v", req.Options, err)
	}
}

func resolve(defaults, override decision.Options) (decision.Options, error) {
	request := decisionRequest()
	request.Options = override
	resolved, err := request.Resolve(defaults)
	return resolved.Options, err
}

func TestResolveRefusesAnInvalidRequest(t *testing.T) {
	if _, err := (decision.Request{}).Resolve(decision.Options{Model: "model"}); !errors.Is(err, decision.ErrInvalidRequest) {
		t.Fatalf("Resolve error = %v", err)
	}
}
