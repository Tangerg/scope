package text

import (
	"crypto/sha256"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/chatclient"
	"github.com/Tangerg/scope/eval"
	"github.com/Tangerg/scope/eval/judge"
)

const metricNamespace = "text"

const (
	templateInputName     = "Input"
	templateOutputName    = "Output"
	templateEvidenceName  = "Evidence"
	templateReferenceName = "Reference"
)

// ModelEvaluatorConfig configures an evaluator that asks a chat model.
type ModelEvaluatorConfig struct {
	Model chat.Model
	// ModelID identifies the model and its revision in the metric, which also
	// contains a digest of the prompt.
	ModelID string
	// PromptTemplate replaces the default prompt. It must print every field of
	// the sample, such as {{.Output}}, at its top level.
	PromptTemplate *chatclient.Template
	// Threshold adds a decision to the report. Nil leaves it out.
	Threshold *eval.Score
	// Samples is that of [judge.Config].
	Samples int
}

func (m ModelEvaluatorConfig) prompt[Variables any](fallback string, required ...string) (*chatclient.Template, error) {
	prompt := m.PromptTemplate
	if prompt == nil {
		var err error
		prompt, err = chatclient.ParseTemplate(fallback)
		if err != nil {
			return nil, fmt.Errorf("%w: default prompt: %w", eval.ErrInvalidEvaluatorConfig, err)
		}
	}
	if err := prompt.Require(required...); err != nil {
		return nil, fmt.Errorf("%w: prompt: %w", eval.ErrInvalidEvaluatorConfig, err)
	}
	if _, err := prompt.Render(*new(Variables)); err != nil {
		return nil, fmt.Errorf("%w: prompt: %w", eval.ErrInvalidEvaluatorConfig, err)
	}
	return prompt, nil
}

func newModelEvaluator[Subject, Variables any](
	config ModelEvaluatorConfig,
	metric eval.Metric,
	defaultPrompt string,
	variables func(Subject) Variables,
	required ...string,
) (eval.Evaluator[Subject], error) {
	prompt, err := config.prompt[Variables](defaultPrompt, required...)
	if err != nil {
		return nil, err
	}
	return judge.NewEvaluator(judge.Config[Subject]{
		Model: config.Model, Metric: metric, Threshold: config.Threshold, Samples: config.Samples,
		ModelID: config.ModelID, RubricID: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(prompt.Source()))),
		Prompt: func(subject Subject) (chat.Message, error) {
			return prompt.UserMessage(variables(subject))
		},
	})
}
