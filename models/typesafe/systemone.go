package typesafe

import (
	jsonv2 "encoding/json/v2"
	"fmt"
	"strconv"

	sdk "github.com/Tangerg/typesafe-sdk-go"

	"github.com/Tangerg/scope/core/decision"
)

const requestIDMetadataKey = "typesafe/request_id"

func systemOneRequest(request decision.Request) *sdk.SystemOneRequest {
	questions := make(sdk.Questions, request.QuestionCount())
	for i := range request.QuestionCount() {
		question := request.Question(i)
		switch {
		case question.Predicate != nil:
			predicate := &sdk.NoulQuestion{Instructions: question.Instructions}
			if question.Predicate.Yes != "" || question.Predicate.No != "" {
				predicate.Criteria = &sdk.NoulCriteria{}
				if question.Predicate.Yes != "" {
					predicate.Criteria.True = question.Predicate.Yes
				}
				if question.Predicate.No != "" {
					predicate.Criteria.False = question.Predicate.No
				}
			}
			questions[question.Name] = predicate
		case question.Choice != nil:
			criteria := make(sdk.ChoiceCriteria, len(question.Choice.Options))
			for option, description := range question.Choice.Options {
				if description == "" {
					criteria[option] = nil
				} else {
					criteria[option] = description
				}
			}
			questions[question.Name] = &sdk.ChoiceQuestion{Instructions: question.Instructions, Criteria: criteria}
		case question.Score != nil:
			levels := make(sdk.ScoreCriteria, len(question.Score.Levels))
			for i, description := range question.Score.Levels {
				levels[i] = description
			}
			questions[question.Name] = &sdk.ScoreQuestion{Instructions: question.Instructions, Criteria: levels}
		}
	}
	return &sdk.SystemOneRequest{State: request.Input(), Questions: questions, Model: request.Options.Model}
}

// The SDK's usage fields default to zero and its probability maps admit null
// values as zero. Read those facts with presence and duplicate-key checks.
type responseFacts struct {
	Model string `json:"model"`
	Usage *struct {
		InputTokens  *int64 `json:"input_tokens"`
		OutputTokens *int64 `json:"output_tokens"`
	} `json:"usage"`
	Answers map[string]struct {
		Probabilities map[string]decision.Probability `json:"probabilities"`
	} `json:"answers"`
}

func systemOneResponse(native *sdk.SystemOneResult, request decision.Request) (*decision.Response, error) {
	var facts responseFacts
	if err := jsonv2.Unmarshal(native.Meta.Body, &facts); err != nil {
		return nil, fmt.Errorf("%w: decode TypeSafe response facts: %w", decision.ErrInvalidResponse, err)
	}
	if len(facts.Answers) != request.QuestionCount() || len(native.Answers) != request.QuestionCount() {
		return nil, fmt.Errorf("%w: TypeSafe answer count differs from the question count", decision.ErrInvalidResponse)
	}
	response := &decision.Response{
		Answers:  make([]decision.Answer, 0, request.QuestionCount()),
		Metadata: &decision.ResponseMetadata{Model: facts.Model},
	}
	if facts.Usage != nil && (facts.Usage.InputTokens != nil || facts.Usage.OutputTokens != nil) {
		response.Metadata.Usage = &decision.Usage{InputTokens: facts.Usage.InputTokens, OutputTokens: facts.Usage.OutputTokens}
	}
	if native.Meta.RequestID != "" {
		if err := response.Metadata.Extra.Set(requestIDMetadataKey, native.Meta.RequestID); err != nil {
			return nil, fmt.Errorf("%w: %w", decision.ErrInvalidResponse, err)
		}
	}
	for i := range request.QuestionCount() {
		question := request.Question(i)
		values, found := facts.Answers[question.Name]
		if !found {
			return nil, fmt.Errorf("%w: missing TypeSafe answer for %q", decision.ErrInvalidResponse, question.Name)
		}
		answer, err := projectAnswer(question, native.Answers[question.Name], values.Probabilities)
		if err != nil {
			return nil, fmt.Errorf("TypeSafe answer %q: %w", question.Name, err)
		}
		response.Answers = append(response.Answers, answer)
	}
	if err := response.ValidateFor(request); err != nil {
		return nil, err
	}
	return response, nil
}

func projectAnswer(question decision.Question, native sdk.Answer, probabilities map[string]decision.Probability) (decision.Answer, error) {
	answer := decision.Answer{Name: question.Name}
	switch value := native.(type) {
	case *sdk.NoulAnswer:
		answer.Predicate = new(decision.Probability(value.Noul))
	case *sdk.ChoiceAnswer:
		if question.Choice == nil || len(probabilities) != len(question.Choice.Options) {
			return decision.Answer{}, fmt.Errorf("%w: choice probabilities do not match the options", decision.ErrInvalidResponse)
		}
		answer.Choice = &decision.ChoiceAnswer{Option: value.Choice, Confidence: new(decision.Probability(value.Confidence)), Probabilities: probabilities}
	case *sdk.ScoreAnswer:
		if question.Score == nil || len(value.Legend) != len(question.Score.Levels) || len(probabilities) != len(question.Score.Levels) {
			return decision.Answer{}, fmt.Errorf("%w: score legend or probabilities do not match the rubric", decision.ErrInvalidResponse)
		}
		levels := make(map[int]decision.Probability, len(probabilities))
		for level, description := range question.Score.Levels {
			probability, found := probabilities[strconv.Itoa(level)]
			if legend, ok := value.Legend[level].(string); !found || !ok || legend != description {
				return decision.Answer{}, fmt.Errorf("%w: score result does not match rubric level %d", decision.ErrInvalidResponse, level)
			}
			levels[level] = probability
		}
		answer.Score = &decision.ScoreAnswer{Value: new(value.Score), Confidence: new(decision.Probability(value.Confidence)), Probabilities: levels}
	default:
		return decision.Answer{}, fmt.Errorf("%w: unrecognized TypeSafe answer", decision.ErrInvalidResponse)
	}
	return answer, nil
}
