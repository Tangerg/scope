package protocol

import (
	"errors"
	"fmt"

	"google.golang.org/genai"

	"github.com/Tangerg/scope/core/invocation"
)

type generationStream struct {
	responseID    string
	modelVersion  string
	finishReason  genai.FinishReason
	candidateSeen bool
}

func (g generationStream) advance(response *genai.GenerateContentResponse) (generationStream, error) {
	if response == nil {
		return g, errNilGenerationResponse
	}
	if err := adoptStreamConstant(&g.responseID, response.ResponseID, "response id"); err != nil {
		return g, err
	}
	if err := adoptStreamConstant(&g.modelVersion, response.ModelVersion, "model version"); err != nil {
		return g, err
	}
	candidate, err := singleGenerationCandidate(response)
	if err != nil {
		if _, refused := errors.AsType[*refusalError](err); refused && g.candidateSeen {
			return g, errors.New("prompt block after a generation candidate")
		}
		return g, err
	}
	if err := g.admitAfterFinish(candidate); err != nil {
		return g, err
	}
	if candidate != nil && isProtocolStopReason(candidate.FinishReason) {
		g.finishReason = candidate.FinishReason
	}
	g.candidateSeen = g.candidateSeen || candidate != nil
	return g, nil
}

func (g generationStream) finished() bool { return g.finishReason != "" }

// An error after the whole answer contradicts it.
func (g generationStream) failure(err error) error {
	if g.finished() {
		return &invocation.Failure{Kind: invocation.FailureUnknown, Cause: err}
	}
	return err
}

func (g generationStream) admitAfterFinish(candidate *genai.Candidate) error {
	if candidate == nil || !g.finished() {
		return nil
	}
	if candidate.Content != nil && len(candidate.Content.Parts) > 0 {
		return errors.New("content after finish reason")
	}
	if isProtocolStopReason(candidate.FinishReason) {
		return errors.New("more than one finish reason")
	}
	return nil
}

func adoptStreamConstant(recorded *string, observed, name string) error {
	if observed == "" {
		return nil
	}
	if *recorded != "" && observed != *recorded {
		return fmt.Errorf("%s changed from %q to %q", name, *recorded, observed)
	}
	*recorded = observed
	return nil
}

func singleGenerationCandidate(response *genai.GenerateContentResponse) (*genai.Candidate, error) {
	if response == nil {
		return nil, errNilGenerationResponse
	}
	if refusal := promptRefusal(response); refusal != nil {
		if len(response.Candidates) != 0 {
			return nil, errors.New("prompt block also returned generation candidates")
		}
		return nil, refusal
	}
	if len(response.Candidates) > 1 {
		return nil, fmt.Errorf("generation returned %d candidates, want at most 1", len(response.Candidates))
	}
	if len(response.Candidates) == 0 {
		return nil, nil
	}
	candidate := response.Candidates[0]
	if candidate == nil {
		return nil, errors.New("nil generation candidate")
	}
	if candidate.Index != 0 {
		return nil, fmt.Errorf("generation candidate index is %d, want 0", candidate.Index)
	}
	return candidate, nil
}

// geminiBlockReasonUnspecified is how the Gemini API spells
// [genai.BlockedReasonUnspecified].
const geminiBlockReasonUnspecified genai.BlockedReason = "BLOCK_REASON_UNSPECIFIED"

func promptRefusal(response *genai.GenerateContentResponse) *refusalError {
	feedback := response.PromptFeedback
	if feedback == nil || feedback.BlockReason == "" ||
		feedback.BlockReason == genai.BlockedReasonUnspecified || feedback.BlockReason == geminiBlockReasonUnspecified {
		return nil
	}
	reason := fmt.Sprintf("prompt blocked (%s)", feedback.BlockReason)
	if feedback.BlockReasonMessage != "" {
		reason += ": " + feedback.BlockReasonMessage
	}
	return &refusalError{reason: reason}
}
