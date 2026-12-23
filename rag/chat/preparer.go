// Package chat augments chat requests with retrieved documents, and implements
// stages of [github.com/Tangerg/scope/rag] with chat models.
package chat

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"slices"

	"github.com/samber/lo"

	corechat "github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/rag"
)

var (
	ErrNilResponse = errors.New("rag: chat model returned a nil response")
	// ErrNoFinalUserMessage reports a request whose last message is not a user
	// message.
	ErrNoFinalUserMessage = errors.New("rag: chat request must end with a user message")
)

type PreparerConfig struct {
	Retriever rag.Retriever
	// QueryTransformer, if set, makes the query for the Retriever from the
	// conversation. The Augmenter receives the text of the user message in any
	// case.
	QueryTransformer ConversationTransformer

	// Augmenter adds the retrieved documents to the user message.
	// [rag.IdentityAugmenter] leaves the message as it is.
	Augmenter rag.Augmenter
	// Budget, if set, checks the augmented request.
	Budget corechat.RequestBudget
}

func (p PreparerConfig) validate() error {
	if lo.IsNil(p.Retriever) {
		return rag.ErrNilRetriever
	}
	if lo.IsNil(p.Augmenter) {
		return rag.ErrNilAugmenter
	}
	return nil
}

// Preparer retrieves documents for the last message of a chat request, which
// must be a user message, and augments the message with them. It is safe for
// concurrent use if its Retriever, Augmenter, and QueryTransformer are.
//
// A replacement text requires a user message with exactly one text part, whose
// other parts keep their place. For any other message Prepare returns
// [rag.ErrInvalidAugmentation].
type Preparer struct {
	retriever        rag.Retriever
	augmenter        rag.Augmenter
	queryTransformer ConversationTransformer
	budget           corechat.RequestBudget
}

// PreparedRequest is an augmented request with what was retrieved for it. It is
// immutable and can be sent more than once without another retrieval. The zero
// value is invalid.
type PreparedRequest struct {
	request    *corechat.Request
	candidates rag.Candidates
	citations  rag.Citations
}

func (p *PreparedRequest) replaceFinalUserText(text string) error {
	original := &p.request.Messages[len(p.request.Messages)-1]
	textIndex := -1
	for index, part := range original.Parts {
		if part.Kind != corechat.PartText {
			continue
		}
		if textIndex >= 0 {
			return fmt.Errorf("%w: text rewrite requires exactly one text part", rag.ErrInvalidAugmentation)
		}
		textIndex = index
	}
	if textIndex < 0 {
		return fmt.Errorf("%w: text rewrite requires exactly one text part", rag.ErrInvalidAugmentation)
	}
	original.Parts[textIndex].Text = text
	return nil
}

// Retrieval holds what was retrieved for a request and what its prompt cites.
type Retrieval struct {
	Candidates rag.Candidates
	Citations  rag.Citations
}

// Retrieval returns a copy.
func (p PreparedRequest) Retrieval() Retrieval {
	return Retrieval{Candidates: p.candidates.Clone(), Citations: p.citations}
}

func NewPreparer(config PreparerConfig) (*Preparer, error) {
	if err := config.validate(); err != nil {
		return nil, err
	}
	return &Preparer{retriever: config.Retriever, augmenter: config.Augmenter, queryTransformer: config.QueryTransformer, budget: config.Budget}, nil
}

// Prepare returns an augmented copy of request.
func (p *Preparer) Prepare(ctx context.Context, request *corechat.Request) (PreparedRequest, error) {
	if err := request.Validate(); err != nil {
		return PreparedRequest{}, err
	}
	prepared := PreparedRequest{request: request.Clone()}
	messages := prepared.request.Messages
	last := len(messages) - 1
	if messages[last].Role != corechat.RoleUser {
		return PreparedRequest{}, ErrNoFinalUserMessage
	}
	query, err := rag.NewQuery(messages[last].Text())
	if err != nil {
		return PreparedRequest{}, fmt.Errorf("rag: build query from final user message: %w", err)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return PreparedRequest{}, ctxErr
	}
	retrievalQuery, err := p.transformQuery(ctx, query, messages[:last])
	if err != nil {
		return PreparedRequest{}, err
	}
	candidates, err := p.retriever.Retrieve(ctx, retrievalQuery)
	if err != nil {
		return PreparedRequest{}, err
	}
	if candidateErr := candidates.Validate(); candidateErr != nil {
		return PreparedRequest{}, candidateErr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return PreparedRequest{}, ctxErr
	}
	augmentation, err := p.augmenter.Augment(ctx, query, candidates)
	if err != nil {
		return PreparedRequest{}, err
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return PreparedRequest{}, ctxErr
	}
	prepared.candidates = candidates
	prepared.citations = augmentation.Citations()
	if text, replace := augmentation.ReplacementText(); replace {
		if err := prepared.replaceFinalUserText(text); err != nil {
			return PreparedRequest{}, err
		}
	}
	if p.budget.Valid() {
		limit, checkErr := p.budget.Check(ctx, prepared.request)
		if checkErr != nil {
			return PreparedRequest{}, checkErr
		}
		if limit != nil {
			return PreparedRequest{}, limit
		}
	}
	return prepared, nil
}

func (p *Preparer) transformQuery(ctx context.Context, query rag.Query, history []corechat.Message) (rag.Query, error) {
	if lo.IsNil(p.queryTransformer) {
		return query, nil
	}
	input := ConversationQuery{query: query, history: slices.Clone(history)}
	transformed, err := p.queryTransformer.Transform(ctx, input)
	if err != nil {
		return rag.Query{}, err
	}
	if err := ctx.Err(); err != nil {
		return rag.Query{}, err
	}
	if err := transformed.Validate(); err != nil {
		return rag.Query{}, err
	}
	return transformed, nil
}

func (p PreparedRequest) Call(ctx context.Context, next corechat.Model) (*corechat.Response, error) {
	if p.request == nil {
		return nil, fmt.Errorf("%w: unprepared request", corechat.ErrInvalidRequest)
	}
	if lo.IsNil(next) {
		return nil, errors.New("rag: chat model is nil")
	}
	response, err := next.Call(ctx, p.request.Clone())
	if response == nil && err == nil {
		return nil, ErrNilResponse
	}
	return response, err
}

func (p PreparedRequest) Stream(ctx context.Context, next corechat.Streamer) iter.Seq2[*corechat.ResponseDelta, error] {
	return func(yield func(*corechat.ResponseDelta, error) bool) {
		if p.request == nil {
			yield(nil, fmt.Errorf("%w: unprepared request", corechat.ErrInvalidRequest))
			return
		}
		if lo.IsNil(next) {
			yield(nil, errors.New("rag: chat streamer is nil"))
			return
		}
		sequence := next.Stream(ctx, p.request.Clone())
		if sequence == nil {
			yield(nil, corechat.ErrNilStream)
			return
		}
		for delta, err := range sequence {
			if delta == nil && err == nil {
				err = ErrNilResponse
			}
			if !yield(delta, err) || err != nil {
				return
			}
		}
	}
}
