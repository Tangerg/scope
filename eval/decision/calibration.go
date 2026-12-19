// Package decision compares probability calibration on labeled decision cases.
package decision

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	coredecision "github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/decision/chatmodel"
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
	Samples        int
	Refused        int
	Failed         int
	TruePositives  int
	TrueNegatives  int
	FalsePositives int
	FalseNegatives int
	BrierScore     *float64
	Bins           []Bin
	Usage          []metering.Receipt
}

func (c *Calibration) record(receipt metering.Receipt) error {
	c.Usage = append(c.Usage, receipt)
	return nil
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
	result := Comparison{
		Decision: Calibration{Samples: len(samples), Bins: make([]Bin, config.Bins)},
		Chat:     Calibration{Samples: len(samples), Bins: make([]Bin, config.Bins)},
	}
	decisionUsage := metering.NewRecorder(result.Decision.record)
	chatUsage := metering.NewRecorder(result.Chat.record)
	// Keep the original generation receipt even if its output cannot be
	// interpreted as a judgment. It can include chat-only token breakdowns.
	baseline, err := chatmodel.New(chat.ModelFunc(func(ctx context.Context, request *chat.Request) (*chat.Response, error) {
		response, callErr := config.Baseline.Call(ctx, request)
		return response, chatUsage.RecordChat(metering.Generation, "", response, callErr)
	}))
	if err != nil {
		return Comparison{}, err
	}
	var decisionPaired, chatPaired float64
	for _, sample := range samples {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		request := sample.Request.Clone()
		response, callErr := config.Model.Call(ctx, request)
		callErr = decisionUsage.RecordDecision("", response, callErr)
		decisionProbability := result.Decision.observe(sample, config.Threshold, response, callErr)
		chatRequest := sample.Request.Clone()
		chatRequest.Options = coredecision.Options{} // the independently configured baseline owns its model
		generated, baselineErr := baseline.Call(ctx, chatRequest)
		chatProbability := result.Chat.observe(sample, config.Threshold, generated, baselineErr)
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

func (c *Calibration) observe(sample Sample, threshold coredecision.Probability, response *coredecision.Response, callErr error) *coredecision.Probability {
	if callErr != nil || response.ValidateFor(sample.Request) != nil {
		c.Failed++
		return nil
	}
	answer := response.First()
	if answer.Refusal != nil {
		c.Refused++
		return nil
	}
	c.add(*answer.Predicate, threshold, sample.Label)
	return answer.Predicate
}

func (c Calibration) Answered() int {
	return c.Correct() + c.FalsePositives + c.FalseNegatives
}

func (c Calibration) Correct() int {
	return c.TruePositives + c.TrueNegatives
}

func (c *Calibration) add(probability, threshold coredecision.Probability, label bool) {
	positive := probability >= threshold
	switch {
	case positive && label:
		c.TruePositives++
	case positive:
		c.FalsePositives++
	case label:
		c.FalseNegatives++
	default:
		c.TrueNegatives++
	}
	if c.BrierScore == nil {
		c.BrierScore = new(float64)
	}
	*c.BrierScore += (loss(probability, label) - *c.BrierScore) / float64(c.Answered())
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
