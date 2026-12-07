// Package decision compares probability calibration on labeled decision cases.
package decision

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/chatclient"
	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/metering"
)

type Sample struct {
	Request *coredecision.Request
	Label   bool
}

type Bin struct {
	Count             int
	MeanProbability   float64
	ObservedFrequency float64
}

type Calibration struct {
	Samples    int
	Answered   int
	Refused    int
	Failed     int
	Correct    int
	BrierScore *float64
	Bins       []Bin
	Usage      []metering.Receipt
}

type Comparison struct {
	Decision                             Calibration
	Chat                                 Calibration
	Paired                               int
	DecisionPairedBrier, ChatPairedBrier *float64
}

type Config struct {
	Model     coredecision.Model
	Baseline  chat.Model
	Threshold coredecision.Probability
	Bins      int
}

type chatJudgment struct {
	Probability *coredecision.Probability `json:"probability"`
}

// Compare runs both models on each labeled predicate. It reports abstention
// and failure separately. Paired scores use only jointly answered cases.
func Compare(ctx context.Context, config Config, samples []Sample) (Comparison, error) {
	if lo.IsNil(config.Model) || lo.IsNil(config.Baseline) || config.Bins <= 0 || config.Bins > 100 || len(samples) == 0 {
		return Comparison{}, errors.New("eval/decision: models, 1–100 bins and labeled samples are required")
	}
	if err := config.Threshold.Validate(); err != nil {
		return Comparison{}, err
	}
	for i, sample := range samples {
		if err := sample.Request.Validate(); err != nil {
			return Comparison{}, fmt.Errorf("eval/decision: sample %d: %w", i, err)
		}
		if len(sample.Request.Questions) != 1 || sample.Request.Questions[0].Predicate == nil {
			return Comparison{}, fmt.Errorf("eval/decision: sample %d must have one predicate", i)
		}
	}
	format, err := chatclient.JSONSchema[chatJudgment](chatclient.JSONSchemaConfig{Name: "predicate_probability"})
	if err != nil {
		return Comparison{}, err
	}
	result := Comparison{
		Decision: Calibration{Samples: len(samples), Bins: make([]Bin, config.Bins)},
		Chat:     Calibration{Samples: len(samples), Bins: make([]Bin, config.Bins)},
	}
	var decisionPaired, chatPaired float64
	for _, sample := range samples {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		request := sample.Request.Clone()
		response, err := config.Model.Call(ctx, request)
		result.Decision.Usage = append(result.Decision.Usage, metering.DecisionCall("", response))
		var decisionProbability, chatProbability *coredecision.Probability
		if err != nil || response.ValidateFor(request) != nil {
			result.Decision.Failed++
		} else if response.Answers[0].Refusal != nil {
			result.Decision.Refused++
		} else {
			decisionProbability = response.Answers[0].Predicate
			result.Decision.add(*decisionProbability, config.Threshold, sample.Label)
		}

		input, err := jsonv2.Marshal(chatCase{Input: json.RawMessage(sample.Request.Input), Question: sample.Request.Questions[0].Instructions,
			Predicate: *sample.Request.Questions[0].Predicate})
		if err != nil {
			return result, err
		}
		chatRequest := &chat.Request{Options: chat.Options{OutputFormat: new(format.Contract())}, Messages: []chat.Message{
			chat.NewSystemMessage("Estimate the probability that the supplied predicate is true for the supplied data. Use a number from zero to one."),
			chat.NewUserMessage(chat.NewTextPart(string(input))),
		}}
		baseline, err := config.Baseline.Call(ctx, chatRequest)
		result.Chat.Usage = append(result.Chat.Usage, metering.Chat(metering.Generation, "", baseline))
		if err != nil {
			result.Chat.Failed++
		} else if judgment, err := format.Decode(baseline); err == nil && judgment.Probability != nil {
			chatProbability = judgment.Probability
			result.Chat.add(*chatProbability, config.Threshold, sample.Label)
		} else if refusal, ok := errors.AsType[*chatclient.OutputCompletionError](err); ok && refusal.Refusal != "" {
			result.Chat.Refused++
		} else {
			result.Chat.Failed++
		}
		if decisionProbability != nil && chatProbability != nil {
			result.Paired++
			decisionPaired += loss(*decisionProbability, sample.Label)
			chatPaired += loss(*chatProbability, sample.Label)
		}
	}
	if result.Paired != 0 {
		result.DecisionPairedBrier = new(decisionPaired / float64(result.Paired))
		result.ChatPairedBrier = new(chatPaired / float64(result.Paired))
	}
	return result, ctx.Err()
}

type chatCase struct {
	Input     json.RawMessage                `json:"input"`
	Question  string                         `json:"question"`
	Predicate coredecision.PredicateQuestion `json:"predicate"`
}

func (c *Calibration) add(probability, threshold coredecision.Probability, label bool) {
	c.Answered++
	if (probability >= threshold) == label {
		c.Correct++
	}
	if c.BrierScore == nil {
		c.BrierScore = new(float64)
	}
	*c.BrierScore += (loss(probability, label) - *c.BrierScore) / float64(c.Answered)
	p := float64(probability)
	bin := &c.Bins[min(int(p*float64(len(c.Bins))), len(c.Bins)-1)]
	bin.Count++
	bin.MeanProbability += (p - bin.MeanProbability) / float64(bin.Count)
	observed := 0.
	if label {
		observed = 1
	}
	bin.ObservedFrequency += (observed - bin.ObservedFrequency) / float64(bin.Count)
}

func loss(probability coredecision.Probability, label bool) float64 {
	p := float64(probability)
	if label {
		p = 1 - p
	}
	return p * p
}
