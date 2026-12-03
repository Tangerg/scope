package generator

import (
	"bytes"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/chat"

	modelcatalog "github.com/Tangerg/scope/models/catalog"
)

func TestGeneratePreservesReasoningSupportWithoutInventingALadder(t *testing.T) {
	fixture := newGeneratorFixture(t)
	m := fixture.capabilities["minimax"].Models["model"]
	m.Capabilities.Reasoning = nativeReasoning{Supported: new(true)}
	m.Capabilities.Reasoning.Default.Type = "toggle"
	m.Capabilities.Reasoning.Default.Value = []byte("true")
	fixture.capabilities["minimax"].Models[m.ID] = m
	if err := Generate(t.Context(), fixture.write(t)); err != nil {
		t.Fatal(err)
	}
	models := fixture.catalog(t)["minimax"]
	if len(models) != 1 || !models[0].Reasoning.Supported || len(models[0].Reasoning.Levels) != 0 || models[0].Reasoning.DefaultLevel != "" {
		t.Fatalf("missing ladder changed source reasoning support: %+v", models)
	}
}

type generatorFixture struct {
	directory    string
	api          map[string]apiProvider
	capabilities map[string]capabilityProvider
}

func capabilityFixture(id string, supported bool) capabilityModel {
	m := capabilityModel{ID: id}
	m.Capabilities.Reasoning.Supported = new(supported)
	return m
}

func newGeneratorFixture(t *testing.T) *generatorFixture {
	t.Helper()
	fixture := &generatorFixture{
		directory: t.TempDir(), api: make(map[string]apiProvider), capabilities: make(map[string]capabilityProvider),
	}
	for provider, source := range providerSources {
		var binding apiModelProvider
		switch provider {
		case providerAzureOpenAI:
			binding.NPM = azureOpenAILibrary
		case providerVertexAI:
			binding.NPM = googleVertexLibrary
		}
		fixture.api[source] = apiProvider{ID: source, apiModelProvider: binding, Models: map[string]apiModel{"model": {
			ID: "model", Name: "Model", Cost: &apiCost{Input: new(1.0), Output: new(2.0)},
		}}}
		model := capabilityFixture("model", true)
		model.Capabilities.Reasoning.Effort = []string{"medium", "high"}
		model.Capabilities.Reasoning.Default.Type = "effort"
		model.Capabilities.Reasoning.Default.Value = []byte(`"high"`)
		fixture.capabilities[source] = capabilityProvider{ID: source, Models: map[string]capabilityModel{model.ID: model}}
	}
	return fixture
}

func (g *generatorFixture) write(t *testing.T) Config {
	t.Helper()
	config := Config{Source: g.directory, Directory: g.directory}
	stable, native := config.views()
	for path, data := range map[string]any{stable: g.api, native: g.capabilities} {
		raw, err := jsonv2.Marshal(data)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return config
}

func (g *generatorFixture) catalog(t *testing.T) map[string][]modelcatalog.Model {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(g.directory, "catalog.json"))
	if err != nil {
		t.Fatal(err)
	}
	var snapshot map[string][]modelcatalog.Model
	if err := jsonv2.Unmarshal(raw, &snapshot); err != nil {
		t.Fatal(err)
	}
	return snapshot
}

func TestGenerateOwnsEachProvidersFactsAndPreservesPricingPresence(t *testing.T) {
	fixture := newGeneratorFixture(t)
	fixture.api["openai"].Models["free"] = apiModel{ID: "free", Cost: &apiCost{Input: new(0.0), Output: new(0.0), CacheRead: new(0.0)}}
	fixture.api["openai"].Models["unknown"] = apiModel{ID: "unknown"}
	fixture.api["openai"].Models["embedding-model"] = apiModel{ID: "embedding-model", Type: "embedding"}
	fixture.api["openai"].Models["family-filtered"] = apiModel{ID: "family-filtered", Type: "embedding"}
	fixture.api["openai"].Models["rerank-model"] = apiModel{ID: "rerank-model", Type: "reranking"}
	audio := apiModel{ID: "speech"}
	audio.Modalities.Output = []string{"audio"}
	fixture.api["openai"].Models[audio.ID] = audio
	vertex := apiModel{ID: "model@default", Cost: &apiCost{Input: new(3.0), Output: new(4.0)}}
	fixture.api["google-vertex"] = apiProvider{ID: "google-vertex", apiModelProvider: apiModelProvider{NPM: googleVertexLibrary}, Models: map[string]apiModel{vertex.ID: vertex}}
	for _, id := range []string{"free", "unknown"} {
		fixture.capabilities["openai"].Models[id] = capabilityFixture(id, false)
	}
	native := fixture.capabilities["google-vertex"].Models["model"]
	native.ID = vertex.ID
	native.Capabilities.Reasoning.Default.Value = []byte(`"medium"`)
	fixture.capabilities["google-vertex"].Models[vertex.ID] = native
	config := fixture.write(t)
	if err := os.WriteFile(filepath.Join(config.Directory, "catalog.json"), []byte(`{"retired":[{"id":"obsolete"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Generate(t.Context(), config); err != nil {
		t.Fatal(err)
	}
	providers := fixture.catalog(t)
	if _, present := providers["retired"]; present {
		t.Fatal("a successful refresh retained a retired provider")
	}
	if len(providers) != len(providerSources) {
		t.Fatalf("published %d providers, want %d", len(providers), len(providerSources))
	}
	path := filepath.Join(config.Directory, "catalog.json")
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = Generate(t.Context(), config); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(after, before) || !bytes.HasSuffix(after, []byte("\n")) {
		t.Fatalf("repeated generation changed the published catalog: %s, %v", after, err)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Fatalf("published catalog permissions: %v, %v", info, err)
	}
	openai := providers["openai"]
	if len(openai) != 3 || openai[0].ID != "free" || openai[1].ID != "model" || openai[2].ID != "unknown" {
		t.Fatalf("filtered and ordered models: %+v", openai)
	}
	free := openai[0]
	if cost, err := free.Pricing.Cost(chat.Usage{InputTokens: 10}); err != nil || cost != 0 || free.Pricing[0].CacheReadPer1M == nil || *free.Pricing[0].CacheReadPer1M != 0 || free.Pricing[0].CacheWritePer1M != nil {
		t.Fatalf("free pricing presence changed: %+v, cost=%g error=%v", free.Pricing, cost, err)
	}
	if _, err := openai[2].Pricing.Cost(chat.Usage{}); !errors.Is(err, modelcatalog.ErrUnknownPricing) {
		t.Fatalf("unknown pricing fabricated: %v", err)
	}
	if openai[1].Reasoning.DefaultLevel != "high" {
		t.Fatal("native effort default was lost")
	}
	if got := providers["vertexai"][0]; got.ID != "model@default" || got.Reasoning.DefaultLevel != "medium" || got.Pricing[0].InputPer1M != 3 {
		t.Fatalf("Vertex borrowed another provider's facts: %+v", got)
	}
	if got := providers["anthropic"][0]; got.Reasoning.DefaultLevel != "high" || got.Pricing[0].InputPer1M != 1 {
		t.Fatalf("Anthropic provider facts changed: %+v", got)
	}
}

func TestGenerateRejectsConflictsBeforeAnyCatalogWrite(t *testing.T) {
	cases := []struct {
		name   string
		change func(*generatorFixture)
	}{
		{"missing provider", func(f *generatorFixture) { delete(f.api, "openai") }},
		{"identity conflict", func(f *generatorFixture) { f.api["openai"].Models["wrong"] = apiModel{ID: "other"} }},
		{"wrong stable provider", func(f *generatorFixture) { f.api["openai"] = f.api["google"] }},
		{"missing native provider", func(f *generatorFixture) { delete(f.capabilities, "openai") }},
		{"wrong native provider", func(f *generatorFixture) { f.capabilities["openai"] = f.capabilities["google"] }},
		{"missing native model", func(f *generatorFixture) { delete(f.capabilities["openai"].Models, "model") }},
		{"wrong native model", func(f *generatorFixture) { f.capabilities["openai"].Models["model"] = capabilityFixture("other", true) }},
		{"missing support flag", func(f *generatorFixture) { f.capabilities["openai"].Models["model"] = capabilityModel{ID: "model"} }},
		{"effort on non-reasoning model", func(f *generatorFixture) {
			m := f.capabilities["openai"].Models["model"]
			m.Capabilities.Reasoning.Supported = new(false)
			f.capabilities["openai"].Models["model"] = m
		}},
		{"non-string effort default", func(f *generatorFixture) {
			m := f.capabilities["openai"].Models["model"]
			m.Capabilities.Reasoning.Default.Value = []byte("true")
			f.capabilities["openai"].Models["model"] = m
		}},
		{"unknown default effort", func(f *generatorFixture) {
			m := f.capabilities["openai"].Models["model"]
			m.Capabilities.Reasoning.Default.Value = []byte(`"other"`)
			f.capabilities["openai"].Models["model"] = m
		}},
		{"invalid model", func(f *generatorFixture) {
			f.api["openai"].Models["invalid"] = apiModel{ID: "invalid", Knowledge: "2026-13"}
			f.capabilities["openai"].Models["invalid"] = capabilityFixture("invalid", false)
		}},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			fixture := newGeneratorFixture(t)
			test.change(fixture)
			config := fixture.write(t)
			previous := filepath.Join(fixture.directory, "catalog.json")
			if err := os.WriteFile(previous, []byte("previous catalog"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := Generate(t.Context(), config); err == nil {
				t.Fatal("ambiguous generation admitted")
			}
			remaining, err := os.ReadFile(previous)
			if err != nil || string(remaining) != "previous catalog" {
				t.Fatalf("failed validation changed the catalog: %s, %v", remaining, err)
			}
		})
	}
}

func TestGenerateReadsBothPublishedRoutesFromOneSource(t *testing.T) {
	fixture := newGeneratorFixture(t)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /mirror/api.json", func(w http.ResponseWriter, _ *http.Request) {
		if err := jsonv2.MarshalWrite(w, fixture.api); err != nil {
			t.Error(err)
		}
	})
	mux.HandleFunc("GET /mirror/experimental/v2.0/api.json", func(w http.ResponseWriter, _ *http.Request) {
		if err := jsonv2.MarshalWrite(w, fixture.capabilities); err != nil {
			t.Error(err)
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	if err := Generate(t.Context(), Config{Source: server.URL + "/mirror/", Directory: fixture.directory}); err != nil {
		t.Fatal(err)
	}
}

func TestGenerateRetainsSourceAndDestinationFailures(t *testing.T) {
	for _, name := range []string{"missing source", "malformed source", "missing capabilities", "malformed capabilities", "write failure"} {
		t.Run(name, func(t *testing.T) {
			fixture := newGeneratorFixture(t)
			config := fixture.write(t)
			stable, native := config.views()
			var mutationErr error
			switch name {
			case "missing source":
				mutationErr = os.Remove(stable)
			case "malformed source":
				mutationErr = os.WriteFile(stable, []byte(`{`), 0o644)
			case "missing capabilities":
				mutationErr = os.Remove(native)
			case "malformed capabilities":
				mutationErr = os.WriteFile(native, []byte(`{`), 0o644)
			case "write failure":
				mutationErr = os.Mkdir(filepath.Join(config.Directory, "catalog.json"), 0o755)
			}
			if mutationErr != nil {
				t.Fatal(mutationErr)
			}
			if err := Generate(t.Context(), config); err == nil {
				t.Fatal("failed boundary was hidden")
			}
			if name == "write failure" {
				temporary, err := filepath.Glob(filepath.Join(config.Directory, ".catalog-*.json"))
				if err != nil || len(temporary) != 0 {
					t.Fatalf("unpublished temporary files: %v, %v", temporary, err)
				}
			}
		})
	}
	if err := Generate(t.Context(), Config{}); err == nil {
		t.Fatal("missing configuration admitted")
	}
}

func TestNativeModelProjectionKeepsOnlyAdmittedFacts(t *testing.T) {
	model := apiModel{ID: "model", Name: "Named", Knowledge: "2025-01", ReleaseDate: "2026-01-02", LastUpdated: "2026-02-03", Status: statusDeprecated, ToolCall: true, StructuredOutput: true}
	model.Modalities.Input, model.Modalities.Output = []string{"text", "image"}, []string{"text"}
	model.Limit.Context, model.Limit.Input, model.Limit.Output = 100, 80, 20
	projected, err := model.modelInfo(modelcatalog.Reasoning{})
	if err != nil || projected.KnowledgeCutoff != time.Date(2025, time.January, 1, 0, 0, 0, 0, time.UTC) || !projected.Deprecated || !projected.ToolCall || !projected.StructuredOutput || !projected.Reasoning.IsZero() || projected.Limits.MaxInputTokens != 80 || !projected.Modalities.AcceptsInput(modelcatalog.ModalityImage) {
		t.Fatalf("projection=%+v error=%v", projected, err)
	}
	for _, change := range []func(*apiModel){
		func(m *apiModel) { m.Knowledge = "invalid" },
		func(m *apiModel) { m.ReleaseDate = "invalid" },
		func(m *apiModel) { m.LastUpdated = "invalid" },
		func(m *apiModel) { m.Limit.Input = -1 },
		func(m *apiModel) { m.Cost = &apiCost{Input: new(1.0)} },
	} {
		invalid := model
		change(&invalid)
		if _, err := invalid.modelInfo(modelcatalog.Reasoning{}); err == nil {
			t.Fatalf("invalid source model admitted: %+v", invalid)
		}
	}
}

func TestNativePricingAdmitsRequiredRatesAndOrderedContextBands(t *testing.T) {
	for _, raw := range []string{`{}`, `{"input":0}`, `{"output":0}`, `{"input":0,"output":0,"tiers":[{"tier":{"type":"context","size":10},"input":1}]}`, `{"input":0,"output":0,"tiers":[{"tier":{"type":"context","size":0},"input":1,"output":2}]}`} {
		var cost apiCost
		if err := jsonv2.Unmarshal([]byte(raw), &cost); err != nil {
			t.Fatal(err)
		}
		if _, err := cost.pricing(); err == nil {
			t.Errorf("incomplete rates admitted: %s", raw)
		}
	}
	var cost apiCost
	const rates = `{"input":1,"output":2,"cache_read":0,"tiers":[{"tier":{"type":"context","size":20},"input":3,"output":4},{"tier":{"type":"priority","size":10},"input":99,"output":99},{"tier":{"type":"context","size":10},"input":2,"output":3,"cache_write":0}]}`
	if err := jsonv2.Unmarshal([]byte(rates), &cost); err != nil {
		t.Fatal(err)
	}
	bands, err := cost.pricing()
	if err != nil || len(bands) != 3 || bands[1].Threshold != 10 || bands[2].Threshold != 20 || bands[0].CacheReadPer1M == nil || *bands[0].CacheReadPer1M != 0 || bands[1].CacheWritePer1M == nil {
		t.Fatalf("context rates=%+v error=%v", bands, err)
	}
}

type failingReader struct{ failure error }

func (f failingReader) Read([]byte) (int, error) { return 0, f.failure }

func TestSourceReadsAreBoundedAndRetainFailures(t *testing.T) {
	failure := errors.New("source failure")
	if _, err := readSource(failingReader{failure}); !errors.Is(err, failure) {
		t.Fatalf("read error lost: %v", err)
	}
	if _, err := readSource(bytes.NewReader(bytes.Repeat([]byte("x"), int(maximumSourceBytes)+1))); err == nil {
		t.Fatal("unbounded source admitted")
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/failed" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "source")
	}))
	defer server.Close()
	if body, err := fetchSource(t.Context(), server.URL); err != nil || string(body) != "source" {
		t.Fatalf("HTTP source=%q error=%v", body, err)
	}
	if _, err := fetchSource(t.Context(), server.URL+"/failed"); err == nil {
		t.Fatal("failed HTTP status admitted")
	}
	if _, err := fetchSource(t.Context(), "http://bad\x00host"); err == nil {
		t.Fatal("malformed source URL admitted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := fetchSource(ctx, server.URL); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	if _, err := fetchSource(t.Context(), filepath.Join(t.TempDir(), "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing source lost: %v", err)
	}
}
