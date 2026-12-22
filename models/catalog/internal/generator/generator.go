// Package generator publishes endpoint-specific model facts from models.dev.
package generator

import (
	"cmp"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	modelcatalog "github.com/Tangerg/scope/models/catalog"
)

const (
	DefaultSource                 = "https://models.dev"
	maximumSourceBytes            = int64(32 * 1024 * 1024)
	sourceTimeout                 = 30 * time.Second
	statusDeprecated              = "deprecated"
	tierContext                   = "context"
	modelTypeChat                 = "chat"
	modelTypeImage                = "image"
	modelTypeTranscription        = "transcription"
	azureOpenAILibrary            = "@ai-sdk/azure"
	googleVertexLibrary           = "@ai-sdk/google-vertex"
	openAICompatibleLibrary       = "@ai-sdk/openai-compatible"
	vertexOpenMaaSAPI             = "https://${GOOGLE_VERTEX_ENDPOINT}/v1/projects/${GOOGLE_VERTEX_PROJECT}/locations/${GOOGLE_VERTEX_LOCATION}/endpoints/openapi"
	vertexLlama4MaverickModelID   = "meta/llama-4-maverick-17b-128e-instruct-maas"
	googleInteractionsAgentPrefix = "deep-research-"
	geminiModelPrefix             = "gemini-"
	qwenASRModelPrefix            = "qwen3-asr-"
	qwenAudioASRModelPrefix       = "qwen-audio-asr"
	monthDateLayout               = "2006-01"
	generatedFileMode             = 0o644
)

const (
	providerAlibaba     = "alibaba"
	providerAzureOpenAI = "azureopenai"
	providerGoogle      = "google"
	providerOpenRouter  = "openrouter"
	providerVertexAI    = "vertexai"
)

// Each Scope binding reads the matching models.dev endpoint in both views.
var providerSources = map[string]string{
	providerAlibaba:     "alibaba",
	"anthropic":         "anthropic",
	providerAzureOpenAI: "azure",
	"bedrock":           "amazon-bedrock",
	"deepseek":          "deepseek",
	"fireworks":         "fireworks-ai",
	providerGoogle:      "google",
	"groq":              "groq",
	"huggingface":       "huggingface",
	"minimax":           "minimax",
	"mistral":           "mistral",
	"moonshot":          "moonshotai",
	"ollama":            "ollama-cloud",
	"openai":            "openai",
	providerOpenRouter:  "openrouter",
	"together":          "togetherai",
	providerVertexAI:    "google-vertex",
	"xai":               "xai",
	"xiaomi":            "xiaomi",
	"zhipu":             "zhipuai",
}

type apiModel struct {
	ID       string           `json:"id"`
	Type     string           `json:"type"`
	Name     string           `json:"name"`
	Provider apiModelProvider `json:"provider"`

	ToolCall         bool   `json:"tool_call"`
	StructuredOutput bool   `json:"structured_output"`
	Knowledge        string `json:"knowledge"`
	ReleaseDate      string `json:"release_date"`
	LastUpdated      string `json:"last_updated"`
	Status           string `json:"status"`
	Modalities       struct {
		Input  []string `json:"input"`
		Output []string `json:"output"`
	} `json:"modalities"`
	Cost  *apiCost `json:"cost"`
	Limit struct {
		Context int64 `json:"context"`
		Input   int64 `json:"input"`
		Output  int64 `json:"output"`
	} `json:"limit"`
}

func (a apiModel) supportsChat(provider string) bool {
	if !a.conversationalType(provider) {
		return false
	}
	if len(a.Modalities.Output) > 0 && !slices.Contains(a.Modalities.Output, string(modelcatalog.ModalityText)) {
		return false
	}
	if provider == providerGoogle && strings.HasPrefix(a.ID, googleInteractionsAgentPrefix) {
		return false
	}
	// Retired chat identities remain useful for cost attribution. Active rows
	// must use the protocol exposed by the named Scope adapter, not merely share
	// a cloud account with it.
	if a.Status == statusDeprecated {
		return true
	}
	switch provider {
	case providerAzureOpenAI:
		switch a.Provider.NPM {
		case azureOpenAILibrary, openAICompatibleLibrary:
			return true
		}
		return false
	case providerVertexAI:
		switch a.Provider.NPM {
		case googleVertexLibrary:
			return a.Provider.API == ""
		case openAICompatibleLibrary:
			// An OpenAPI surface alone does not establish GenerateContent support.
			// Google's use-maas guide documents this identity through the Gen AI SDK.
			return a.Provider.API == vertexOpenMaaSAPI && a.ID == vertexLlama4MaverickModelID
		default:
			return false
		}
	default:
		return true
	}
}

func (a apiModel) conversationalType(provider string) bool {
	switch a.Type {
	case "", modelTypeChat:
		return true
	case modelTypeImage:
		return provider == providerOpenRouter ||
			(provider == providerGoogle || provider == providerVertexAI) && strings.HasPrefix(a.ID, geminiModelPrefix)
	case modelTypeTranscription:
		return provider == providerAlibaba && (strings.HasPrefix(a.ID, qwenASRModelPrefix) || strings.HasPrefix(a.ID, qwenAudioASRModelPrefix))
	default:
		return false
	}
}

type apiModelProvider struct {
	NPM string `json:"npm"`
	API string `json:"api"`
}

func (a apiModelProvider) withDefaults(defaults apiModelProvider) apiModelProvider {
	return apiModelProvider{NPM: cmp.Or(a.NPM, defaults.NPM), API: cmp.Or(a.API, defaults.API)}
}

func (a apiModel) modelInfo(reasoning modelcatalog.Reasoning) (modelcatalog.Model, error) {
	knowledge, err := parseDate(a.Knowledge)
	if err != nil {
		return modelcatalog.Model{}, fmt.Errorf("knowledge cutoff: %w", err)
	}
	released, err := parseDate(a.ReleaseDate)
	if err != nil {
		return modelcatalog.Model{}, fmt.Errorf("release date: %w", err)
	}
	updated, err := parseDate(a.LastUpdated)
	if err != nil {
		return modelcatalog.Model{}, fmt.Errorf("last update: %w", err)
	}
	pricing, err := a.Cost.pricing()
	if err != nil {
		return modelcatalog.Model{}, err
	}
	info := modelcatalog.Model{
		ID:               a.ID,
		DisplayName:      a.Name,
		KnowledgeCutoff:  knowledge,
		ReleaseDate:      released,
		LastUpdated:      updated,
		Deprecated:       a.Status == statusDeprecated,
		ToolCall:         a.ToolCall,
		StructuredOutput: a.StructuredOutput,
		Pricing:          pricing,
		Reasoning:        reasoning,
		Modalities: modelcatalog.Modalities{
			Input:  toModalities(a.Modalities.Input),
			Output: toModalities(a.Modalities.Output),
		},
		Limits: modelcatalog.Limits{
			ContextWindow:   a.Limit.Context,
			MaxInputTokens:  a.Limit.Input,
			MaxOutputTokens: a.Limit.Output,
		},
	}
	if err := info.Validate(); err != nil {
		return modelcatalog.Model{}, err
	}
	return info, nil
}

type apiRates struct {
	Input      *float64 `json:"input"`
	Output     *float64 `json:"output"`
	CacheRead  *float64 `json:"cache_read"`
	CacheWrite *float64 `json:"cache_write"`
}

// Unknown rates must stay absent; zero-priced tokens are a valid commercial
// fact and cannot serve as an absence marker.
func (a apiRates) band(threshold int64) (modelcatalog.Pricing, error) {
	if a.Input == nil || a.Output == nil {
		return modelcatalog.Pricing{}, errors.New("model cost requires input and output rates")
	}
	return modelcatalog.Pricing{
		Threshold:       threshold,
		InputPer1M:      *a.Input,
		OutputPer1M:     *a.Output,
		CacheReadPer1M:  a.CacheRead,
		CacheWritePer1M: a.CacheWrite,
	}, nil
}

type apiCost struct {
	apiRates
	Tiers []apiTier `json:"tiers"`
}

func (a *apiCost) pricing() (modelcatalog.PricingSchedule, error) {
	if a == nil {
		return nil, nil
	}
	base, err := a.band(0)
	if err != nil {
		return nil, err
	}
	bands := modelcatalog.PricingSchedule{base}
	for _, t := range a.Tiers {
		if t.Tier.Type != tierContext {
			continue
		}
		if t.Tier.Size <= 0 {
			return nil, errors.New("context cost tier requires a positive threshold")
		}
		band, err := t.band(t.Tier.Size)
		if err != nil {
			return nil, fmt.Errorf("context cost tier above %d tokens: %w", t.Tier.Size, err)
		}
		bands = append(bands, band)
	}
	slices.SortFunc(bands, func(a, b modelcatalog.Pricing) int {
		return cmp.Compare(a.Threshold, b.Threshold)
	})
	return bands, nil
}

// apiTier is one models.dev tiered-pricing step: rates that take over
// once the prompt exceeds tier.size tokens (tier.type == "context").
type apiTier struct {
	apiRates
	Tier struct {
		Type string `json:"type"`
		Size int64  `json:"size"`
	} `json:"tier"`
}

type apiProvider struct {
	apiModelProvider
	ID     string              `json:"id"`
	Models map[string]apiModel `json:"models"`
}

type capabilityProvider struct {
	ID     string                     `json:"id"`
	Models map[string]capabilityModel `json:"models"`
}

type capabilityModel struct {
	ID           string `json:"id"`
	Capabilities struct {
		Reasoning nativeReasoning `json:"reasoning"`
	} `json:"capabilities"`
}

type nativeReasoning struct {
	Supported *bool    `json:"supported"`
	Effort    []string `json:"effort,omitempty"`
	Default   struct {
		Type  string         `json:"type"`
		Value jsontext.Value `json:"value,omitzero"`
	} `json:"default,omitzero"`
}

func (n nativeReasoning) reasoning() (modelcatalog.Reasoning, error) {
	if n.Supported == nil {
		return modelcatalog.Reasoning{}, errors.New("missing native reasoning support flag")
	}
	result := modelcatalog.Reasoning{Supported: *n.Supported, Levels: n.Effort}
	if n.Default.Type == "effort" {
		if err := jsonv2.Unmarshal(n.Default.Value, &result.DefaultLevel); err != nil {
			return modelcatalog.Reasoning{}, fmt.Errorf("native default effort: %w", err)
		}
		if result.DefaultLevel == "" {
			return modelcatalog.Reasoning{}, errors.New("native default effort is empty")
		}
	}
	return result, nil
}

type Config struct {
	Source    string
	Directory string
}

func (c Config) validate() error {
	if c.Source == "" || c.Directory == "" {
		return errors.New("catalog generator: source and directory are required")
	}
	return nil
}

// models.dev serves two public routes from two files in its static build.
func (c Config) views() (string, string) {
	if remoteSource(c.Source) {
		base := strings.TrimRight(c.Source, "/")
		return base + "/api.json", base + "/experimental/v2.0/api.json"
	}
	return filepath.Join(c.Source, "_api.json"), filepath.Join(c.Source, "_experimental_v2.0_api.json")
}

func Generate(ctx context.Context, config Config) error {
	if err := config.validate(); err != nil {
		return err
	}
	stable, nativeView := config.views()
	api, err := loadProviders[apiProvider](ctx, stable)
	if err != nil {
		return fmt.Errorf("load %s: %w", stable, err)
	}
	capabilities, err := loadProviders[capabilityProvider](ctx, nativeView)
	if err != nil {
		return fmt.Errorf("load %s: %w", nativeView, err)
	}
	// Validate every provider before publishing the snapshot.
	generated := make(map[string][]modelcatalog.Model, len(providerSources))
	for provider, source := range providerSources {
		sourceProvider, found := api[source]
		if !found || sourceProvider.ID != source {
			return fmt.Errorf("provider %q missing or misidentified in the stable view", source)
		}
		native, found := capabilities[source]
		if !found || native.ID != source {
			return fmt.Errorf("provider %q missing or misidentified in the native view", source)
		}
		var models []modelcatalog.Model
		for id, sourceModel := range sourceProvider.Models {
			sourceModel.Provider = sourceModel.Provider.withDefaults(sourceProvider.apiModelProvider)
			if !sourceModel.supportsChat(provider) {
				continue
			}
			if sourceModel.ID != id {
				return fmt.Errorf("provider %s: model key %q differs from id %q", provider, id, sourceModel.ID)
			}
			nativeModel, found := native.Models[id]
			if !found || nativeModel.ID != id {
				return fmt.Errorf("provider %s model %q missing or misidentified in the native view", provider, id)
			}
			reasoning, err := nativeModel.Capabilities.Reasoning.reasoning()
			if err != nil {
				return fmt.Errorf("provider %s model %s: %w", provider, id, err)
			}
			model, err := sourceModel.modelInfo(reasoning)
			if err != nil {
				return fmt.Errorf("provider %s model %s: %w", provider, id, err)
			}
			models = append(models, model)
		}
		slices.SortFunc(models, func(a, b modelcatalog.Model) int { return cmp.Compare(a.ID, b.ID) })
		generated[provider] = models
	}
	return writeCatalog(filepath.Join(config.Directory, "catalog.json"), generated)
}

func parseDate(value string) (time.Time, error) {
	if value == "" {
		return time.Time{}, nil
	}
	for _, layout := range []string{time.DateOnly, monthDateLayout} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid model date %q", value)
}

func toModalities(in []string) []modelcatalog.Modality {
	if len(in) == 0 {
		return nil
	}
	out := make([]modelcatalog.Modality, len(in))
	for i, s := range in {
		out[i] = modelcatalog.Modality(s)
	}
	return out
}

func remoteSource(source string) bool {
	return strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://")
}

func fetchSource(ctx context.Context, source string) ([]byte, error) {
	if remoteSource(source) {
		deadline, cancel := context.WithTimeout(ctx, sourceTimeout)
		defer cancel()
		request, err := http.NewRequestWithContext(deadline, http.MethodGet, source, http.NoBody)
		if err != nil {
			return nil, err
		}
		resp, err := http.DefaultClient.Do(request)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("fetch %s: HTTP status %s", source, resp.Status)
		}
		return readSource(resp.Body)
	}
	file, err := os.Open(source)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return readSource(file)
}

func loadProviders[P any](ctx context.Context, source string) (map[string]P, error) {
	raw, err := fetchSource(ctx, source)
	if err != nil {
		return nil, err
	}
	var api map[string]P
	if err := jsonv2.Unmarshal(raw, &api); err != nil {
		return nil, err
	}
	return api, nil
}

func readSource(reader io.Reader) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, maximumSourceBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > maximumSourceBytes {
		return nil, fmt.Errorf("catalog source exceeds %d-byte limit", maximumSourceBytes)
	}
	return raw, nil
}

func writeCatalog(path string, models map[string][]modelcatalog.Model) error {
	b, err := jsonv2.Marshal(models, jsonv2.Deterministic(true), jsontext.WithIndent("  "))
	if err != nil {
		return err
	}
	// A failed write must not truncate the previous catalog.
	file, err := os.CreateTemp(filepath.Dir(path), ".catalog-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, writeErr := file.Write(append(b, '\n'))
	if writeErr == nil {
		writeErr = file.Chmod(generatedFileMode)
	}
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}
