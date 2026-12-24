// Package cache provides a semantic cache for a chat model. A [Model] answers a
// request with the stored answer to a similar one.
//
// Only a request that consists of system messages and one user message, all
// plain text, can be answered from the cache. Any other request goes to the
// model.
package cache

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embeddingclient"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/vectorstore"
)

// HitKey is the key, in [chat.ResponseMetadata.Extra], of the similarity that
// made the cache answer a request.
const HitKey = "scope/semantic_cache"

// Index stores the answers of a [Model].
type Index interface {
	// Nearest returns the entry of scope whose direction is most similar to
	// query, with their cosine similarity. It returns false if scope has no
	// entry that is valid at now.
	Nearest(ctx context.Context, scope string, query Direction, now time.Time) (Entry, float64, bool, error)
	// Put stores an entry in its scope. Direction and Entry are immutable, so
	// the index can keep them.
	Put(context.Context, Direction, Entry) error
}

// Config configures a [Model]. An answer is reused only for a request with the
// same system messages and options, and by a Model with the same SharingScope,
// Binding, PolicyRevision, EvidenceRevision, and EmbeddingSpace.
type Config struct {
	Model          chat.Model
	Embedding      embeddingclient.Config
	EmbeddingSpace vectorstore.SpaceID
	Index          Index
	// Admit reports whether a similar answer is good enough for a request. A
	// request that it refuses goes to the model.
	Admit             func(*chat.Request) bool
	SharingScope      string
	Binding           string
	PolicyRevision    string
	EvidenceRevision  string
	MinimumSimilarity float64
	TTL               time.Duration
}

type Model struct {
	model             chat.Model
	encoder           embeddingclient.Client
	index             Index
	admit             func(*chat.Request) bool
	scope             cacheScope
	minimumSimilarity float64
	ttl               time.Duration
}

func New(config Config) (*Model, error) {
	if lo.IsNil(config.Model) || lo.IsNil(config.Index) || config.Admit == nil ||
		strings.TrimSpace(config.SharingScope) == "" || strings.TrimSpace(config.Binding) == "" ||
		strings.TrimSpace(config.PolicyRevision) == "" || strings.TrimSpace(config.EvidenceRevision) == "" ||
		config.TTL <= 0 || math.IsNaN(config.MinimumSimilarity) || config.MinimumSimilarity <= 0 || config.MinimumSimilarity > 1 {
		return nil, errors.New("rag/cache: a model, index, pure-generation policy, explicit scope and valid threshold are required")
	}
	if err := config.EmbeddingSpace.Validate(); err != nil {
		return nil, err
	}
	encoder, err := embeddingclient.New(config.Embedding)
	if err != nil {
		return nil, err
	}
	return &Model{
		model:             config.Model,
		encoder:           encoder,
		index:             config.Index,
		admit:             config.Admit,
		minimumSimilarity: config.MinimumSimilarity,
		ttl:               config.TTL,
		scope: cacheScope{
			SharingScope:     config.SharingScope,
			Binding:          config.Binding,
			PolicyRevision:   config.PolicyRevision,
			EvidenceRevision: config.EvidenceRevision,
			EmbeddingSpace:   config.EmbeddingSpace,
		},
	}, nil
}

type cacheScope struct {
	SharingScope     string
	Binding          string
	PolicyRevision   string
	EvidenceRevision string
	EmbeddingSpace   vectorstore.SpaceID
}

func (c cacheScope) key(request *chat.Request) (string, error) {
	encoded, err := jsonv2.Marshal(struct {
		Scope   cacheScope
		System  []chat.Message
		Options chat.Options
	}{c, request.Messages[:len(request.Messages)-1], request.Options}, jsonv2.Deterministic(true))
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(encoded)
	return hex.EncodeToString(digest[:]), nil
}

func (m *Model) Call(ctx context.Context, request *chat.Request) (*chat.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	if err := request.Validate(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	query, admitted := pureQuery(request)
	if !admitted || !m.admit(request.Clone()) {
		return m.generate(ctx, request, invocation.NoEvidence)
	}
	scope, err := m.scope.key(request)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	coordinates, err := m.encoder.EmbedText(ctx, query)
	if err != nil {
		return nil, invocation.PrerequisiteFailed.Reconcile(err)
	}
	direction, err := scaleDirection(coordinates, coordinates)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
	}
	entry, similarity, found, err := m.index.Nearest(ctx, scope, direction, time.Now())
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
	}
	if found {
		if entry.scope != scope || math.IsNaN(similarity) || similarity < -1 || similarity > 1 {
			return nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: errors.New("rag/cache: index returned invalid evidence")}
		}
		if time.Now().Before(entry.expiresAt) && similarity >= m.minimumSimilarity {
			response := entry.response()
			if checkErr := response.Metadata.Extra.Set(HitKey, similarity); checkErr != nil {
				return nil, checkErr
			}
			return response, ctx.Err()
		}
	}
	response, err := m.generate(ctx, request, invocation.PrerequisiteCompleted)
	if err != nil {
		return response, err
	}
	if answer, reusable := reusableEntry(scope, response, time.Now().Add(m.ttl)); reusable {
		if err := m.index.Put(ctx, direction, answer); err != nil {
			return response, &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
		}
	}
	return response, nil
}

func (m *Model) generate(ctx context.Context, request *chat.Request, work invocation.Evidence) (*chat.Response, error) {
	response, err := m.model.Call(ctx, request)
	if err != nil {
		if response != nil {
			work = invocation.OutputObserved
		}
		return response, work.Reconcile(err)
	}
	if err := response.Validate(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
	}
	return response, nil
}

func pureQuery(request *chat.Request) (string, bool) {
	if len(request.Tools) != 0 || request.Discovery != nil || request.ToolChoice != nil || !request.Options.Extensions.IsZero() {
		return "", false
	}
	last := &request.Messages[len(request.Messages)-1]
	if last.Role != chat.RoleUser || len(last.Parts) != 1 || !plainText(last) {
		return "", false
	}
	for _, message := range request.Messages[:len(request.Messages)-1] {
		if message.Role != chat.RoleSystem || !plainText(&message) {
			return "", false
		}
	}
	return last.Parts[0].Text, true
}

func plainText(message *chat.Message) bool {
	if message == nil || len(message.Parts) == 0 || message.Metadata.Len() != 0 {
		return false
	}
	for _, part := range message.Parts {
		if part.Kind != chat.PartText || len(part.Citations) != 0 || part.Metadata.Len() != 0 {
			return false
		}
	}
	return true
}
