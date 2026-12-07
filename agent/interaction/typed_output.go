package interaction

import (
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/chatclient"
)

const outputFormatFeedback = "Return a complete value that conforms to the requested output format."

// PrepareTypedOutput projects format into the input and composes admission of
// typed output with the configured CompletionValidator. MaxModelCalls bounds
// the entire Interaction, including format corrections. Decode its successful
// ModelResponse with the same format to obtain T.
func PrepareTypedOutput[T any](config Config, input Input, format chatclient.Format[T]) (Config, Input, error) {
	if maximum, bounded := config.MaxModelCalls.Maximum(); !bounded || maximum < 1 {
		return Config{}, Input{}, fmt.Errorf("%w: typed output requires a finite positive MaxModelCalls", ErrInvalidConfig)
	}
	if config.Revision == "" {
		return Config{}, Input{}, fmt.Errorf("%w: typed output requires a validation revision", ErrInvalidConfig)
	}
	if input.Options.OutputFormat != nil {
		return Config{}, Input{}, fmt.Errorf("%w: typed output supplies the input's output format", ErrInvalidInput)
	}
	contract := format.Contract()
	if err := contract.Validate(); err != nil {
		return Config{}, Input{}, err
	}
	input = input.clone()
	input.Options.OutputFormat = &contract
	if err := input.Validate(); err != nil {
		return Config{}, Input{}, err
	}
	validate := config.CompletionValidator
	config.CompletionValidator = func(candidate CompletionCandidate) (CompletionDecision, error) {
		response := candidate.Output().ModelResponse
		if response == nil {
			return CompletionDecision{}, fmt.Errorf("%w: typed output requires a model response", ErrInvalidModelResponse)
		}
		if _, err := format.Decode(response); err != nil {
			if _, outcome := errors.AsType[*chatclient.OutputCompletionError](err); outcome || !errors.Is(err, chatclient.ErrInvalidOutput) {
				return CompletionDecision{}, err
			}
			return RejectCompletion(outputFormatFeedback)
		}
		if validate != nil {
			return validate(candidate)
		}
		return AcceptCompletion(), nil
	}
	return config, input, nil
}
