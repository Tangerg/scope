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
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/embeddingclient"
	"github.com/Tangerg/scope/core/invocation"
	"github.com/Tangerg/scope/core/vector"
)

const HitKey = "scope/semantic_cache"

type Entry struct {
	Scope     string
	Vector    vector.Coordinates[float64]
	Response  *chat.Response
	ExpiresAt time.Time
}

type Index interface {
	Nearest(ctx context.Context, scope string, vector vector.Coordinates[float64], now time.Time) (Entry, float64, bool, error)
	Put(context.Context, Entry) error
}

type Config struct {
	Model     chat.Model
	Embedding embeddingclient.Config
	Index     Index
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
	config  Config
	encoder embeddingclient.Client
}

func New(config Config) (*Model, error) {
	if lo.IsNil(config.Model) || lo.IsNil(config.Index) || config.Admit == nil ||
		strings.TrimSpace(config.SharingScope) == "" || strings.TrimSpace(config.Binding) == "" ||
		strings.TrimSpace(config.PolicyRevision) == "" || strings.TrimSpace(config.EvidenceRevision) == "" ||
		config.TTL <= 0 || math.IsNaN(config.MinimumSimilarity) || config.MinimumSimilarity <= 0 || config.MinimumSimilarity > 1 {
		return nil, errors.New("rag/cache: a model, index, pure-generation policy, explicit scope and valid threshold are required")
	}
	encoder, err := embeddingclient.New(config.Embedding)
	if err != nil {
		return nil, err
	}
	config.Embedding.Options = config.Embedding.Options.Clone()
	return &Model{config: config, encoder: encoder}, nil
}

type scopeKey struct {
	SharingScope     string
	Binding          string
	PolicyRevision   string
	EvidenceRevision string
	EmbeddingOptions embedding.Options
	System           []chat.Message
	Options          chat.Options
}

func (m *Model) Call(ctx context.Context, request *chat.Request) (*chat.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	if err := request.Validate(); err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	query, admitted := pureQuery(request)
	if !admitted || !m.config.Admit(request.Clone()) {
		return m.config.Model.Call(ctx, request)
	}
	key, err := jsonv2.Marshal(scopeKey{
		SharingScope: m.config.SharingScope, Binding: m.config.Binding, PolicyRevision: m.config.PolicyRevision, EvidenceRevision: m.config.EvidenceRevision,
		EmbeddingOptions: m.config.Embedding.Options, System: request.Messages[:len(request.Messages)-1], Options: request.Options,
	}, jsonv2.Deterministic(true))
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	digest := sha256.Sum256(key)
	scope := hex.EncodeToString(digest[:])
	coordinates, err := m.encoder.EmbedText(ctx, query)
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	entry, similarity, found, err := m.config.Index.Nearest(ctx, scope, coordinates, time.Now())
	if err != nil {
		return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	if found {
		if entry.Scope != scope || math.IsNaN(similarity) || similarity < -1 || similarity > 1 || entry.Response.Validate() != nil {
			return nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: errors.New("rag/cache: index returned invalid evidence")}
		}
		if time.Now().Before(entry.ExpiresAt) && similarity >= m.config.MinimumSimilarity && pureOutput(entry.Response) {
			response := entry.Response.Clone()
			response.Metadata = &chat.ResponseMetadata{Usage: &chat.Usage{}}
			if entry.Response.Metadata != nil {
				response.Metadata.Model = entry.Response.Metadata.Model
			}
			if checkErr := response.Metadata.Extra.Set(HitKey, similarity); checkErr != nil {
				return nil, checkErr
			}
			return response, ctx.Err()
		}
	}
	response, err := m.config.Model.Call(ctx, request)
	if err != nil || !pureOutput(response) {
		return response, err
	}
	entry = Entry{Scope: scope, Vector: coordinates, Response: response.Clone(), ExpiresAt: time.Now().Add(m.config.TTL)}
	if err := m.config.Index.Put(ctx, entry); err != nil {
		return response, &invocation.Failure{Kind: invocation.FailureFailed, Cause: err}
	}
	return response, nil
}

func pureQuery(request *chat.Request) (string, bool) {
	if len(request.Tools) != 0 || request.Discovery != nil || request.ToolChoice != nil {
		return "", false
	}
	for index, message := range request.Messages {
		if index == len(request.Messages)-1 {
			return message.Text(), message.Role == chat.RoleUser && len(message.Parts) == 1 && message.Parts[0].Kind == chat.PartText
		}
		if message.Role != chat.RoleSystem {
			return "", false
		}
	}
	return "", false
}

func pureOutput(response *chat.Response) bool {
	if response.Validate() != nil || response.Output.FinishReason != chat.FinishReasonStop || response.Output.Message == nil || len(response.Output.Message.Parts) == 0 {
		return false
	}
	for _, part := range response.Output.Message.Parts {
		if part.Kind != chat.PartText || len(part.Citations) != 0 {
			return false
		}
	}
	return true
}
