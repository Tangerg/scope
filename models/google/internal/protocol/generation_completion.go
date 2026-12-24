package protocol

import (
	"errors"
	"fmt"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/invocation"
)

type refusalError struct{ reason string }

func (r *refusalError) Error() string { return r.reason }

// GenerationFailure returns err, which ended a generation, as the error of a
// call whose invalid responses wrap invalid. A response in which Google refuses
// or cuts the generation is valid, and the call has failed.
func GenerationFailure(invalid, err error) error {
	if refusal, refused := errors.AsType[*refusalError](err); refused {
		return &invocation.Failure{Kind: invocation.FailureFailed, Cause: refusal}
	}
	return fmt.Errorf("%w: %w", invalid, err)
}

func validateProtocolCompletion(response *genai.GenerateContentResponse) error {
	candidate, err := singleGenerationCandidate(response)
	if err != nil {
		return err
	}
	if candidate == nil {
		return errors.New("generation has no candidates")
	}
	return ValidateGenerationCompletion(response)
}

var errNilGenerationResponse = errors.New("nil generation response")

// ValidateGenerationCompletion returns an error unless every candidate finished
// with STOP.
func ValidateGenerationCompletion(response *genai.GenerateContentResponse) error {
	if response == nil {
		return errNilGenerationResponse
	}
	if refusal := promptRefusal(response); refusal != nil {
		return refusal
	}
	if len(response.Candidates) == 0 {
		return errors.New("generation has no candidates")
	}
	for _, candidate := range response.Candidates {
		if candidate == nil {
			return errors.New("nil generation candidate")
		}
		switch candidate.FinishReason {
		case genai.FinishReasonStop:
			continue
		case "", genai.FinishReasonUnspecified:
			return fmt.Errorf("generation has no terminal finish reason (%q)", candidate.FinishReason)
		default:
			return &refusalError{reason: fmt.Sprintf("generation ended with %s", candidate.FinishReason)}
		}
	}
	return nil
}
