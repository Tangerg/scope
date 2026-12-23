package protocol

import (
	"errors"
	"fmt"

	"google.golang.org/genai"
)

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
	if err := protocolPromptBlockError(response); err != nil {
		return err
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
			return fmt.Errorf("generation ended with %s", candidate.FinishReason)
		}
	}
	return nil
}
