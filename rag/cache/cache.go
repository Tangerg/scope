// Package cache offers an opt-in semantic cache for scoped, pure chat
// generation. It is intended for direct model calls with a Host-owned scope.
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
	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
)

const HitKey = "scope/semantic_cache"

// Entry retains only the reusable answer. Provider receipts and opaque replay
// state belong to the call that produced them.
type Entry struct {
	Scope     string
	Vector    vector.Coordinates[float64]
	Text      []string
	Model     string
	ExpiresAt time.Time
}

func (e Entry) response() (*chat.Response, error) {
	message := chat.Message{Role: chat.RoleAssistant, Parts: make([]chat.Part, len(e.Text))}
	for index, text := range e.Text {
		message.Parts[index] = chat.NewTextPart(text)
	}
	return chat.NewResponse(&chat.Output{Message: &message, FinishReason: chat.FinishReasonStop}, &chat.ResponseMetadata{Model: e.Model, Usage: &chat.Usage{}})
}

type Index interface {
	Nearest(ctx context.Context, scope string, vector vector.Coordinates[float64], now time.Time) (Entry, float64, bool, error)
	Put(context.Context, Entry) error
}

type Config struct {
	Model     chat.Model
	Embedding embeddingclient.Config
	// EmbeddingSpace identifies the deployed encoder revision and preprocessing
	// used to compare queries in a shared index.
	EmbeddingSpace vectorstore.SpaceID
	Index          Index
	// Admit identifies generation for which a similar cached reply is suitable.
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
		return m.generate(ctx, request)
	}
	scope, err := m.scope.key(request)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	coordinates, err := m.encoder.EmbedText(ctx, query)
	if err != nil {
		return nil, err
	}
	entry, similarity, found, err := m.index.Nearest(ctx, scope, coordinates, time.Now())
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
	}
	if found {
		response, responseErr := entry.response()
		if entry.Scope != scope || math.IsNaN(similarity) || similarity < -1 || similarity > 1 || responseErr != nil {
			return nil, &invocation.Failure{Kind: invocation.FailureFailed, Cause: errors.Join(errors.New("rag/cache: index returned invalid evidence"), responseErr)}
		}
		if time.Now().Before(entry.ExpiresAt) && similarity >= m.minimumSimilarity {
			if checkErr := response.Metadata.Extra.Set(HitKey, similarity); checkErr != nil {
				return nil, checkErr
			}
			return response, ctx.Err()
		}
	}
	response, err := m.generate(ctx, request)
	if err != nil {
		// The embedding already ran, even if the generator declined dispatch.
		if invocation.ClassifyFailure(err) == invocation.FailureNotExecuted {
			err = &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
		}
		return response, err
	}
	if response.Output.FinishReason != chat.FinishReasonStop || !plainText(response.Output.Message) {
		return response, nil
	}
	parts := response.Output.Message.Parts
	entry = Entry{Scope: scope, Vector: coordinates, Text: make([]string, len(parts)), ExpiresAt: time.Now().Add(m.ttl)}
	for index := range parts {
		entry.Text[index] = parts[index].Text
	}
	if response.Metadata != nil {
		entry.Model = response.Metadata.Model
	}
	if err := m.index.Put(ctx, entry); err != nil {
		return response, &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
	}
	return response, nil
}

func (m *Model) generate(ctx context.Context, request *chat.Request) (*chat.Response, error) {
	response, err := m.model.Call(ctx, request)
	if err != nil {
		return response, err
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
