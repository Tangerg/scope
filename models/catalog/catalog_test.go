package catalog_test

import (
	"testing"

	"github.com/Tangerg/scope/models/catalog"
)

func TestModels(t *testing.T) {
	models := catalog.Models("anthropic")
	if len(models) == 0 {
		t.Fatal("anthropic should have cataloged models")
	}
	id := models[0].ID
	models[0].ID = "changed"
	if len(models[0].Modalities.Input) == 0 {
		t.Fatal("fixture needs an input modality")
	}
	modality := models[0].Modalities.Input[0]
	models[0].Modalities.Input[0] = ""
	again := catalog.Models("anthropic")[0]
	if again.ID != id || again.Modalities.Input[0] != modality {
		t.Fatal("editing a returned model changed the catalog")
	}
	if catalog.Models("Anthropic") != nil {
		t.Fatal("provider identity matched another spelling")
	}
	if catalog.Models("does-not-exist") != nil {
		t.Fatal("unknown provider must return nil")
	}
}

func TestLookup(t *testing.T) {
	info, ok := catalog.LookupModel("anthropic", "claude-opus-5")
	if !ok {
		t.Fatal("known model must be found")
	}
	if len(info.Pricing) == 0 {
		t.Fatal("model info must carry pricing")
	}
	if _, ok := catalog.LookupModel("anthropic", "no-such-model"); ok {
		t.Fatal("unknown model must report ok=false")
	}
	if _, ok := catalog.LookupModel("does-not-exist", "claude-opus-5"); ok {
		t.Fatal("unknown provider must report ok=false")
	}
}

func TestCatalogDoesNotAdvertiseRetiredPerplexitySonar(t *testing.T) {
	for _, id := range []string{"sonar", "sonar-pro", "sonar-reasoning-pro", "sonar-deep-research"} {
		if _, found := catalog.LookupModel("perplexity", id); found {
			t.Fatalf("retired Sonar model %q was advertised for the Agent API", id)
		}
	}
}

func TestMiniMaxReasoningMetadataDoesNotDuplicateNativeAdmission(t *testing.T) {
	model, found := catalog.LookupModel("minimax", "MiniMax-M3.1-Flash")
	if !found || !model.Reasoning.Supported {
		t.Fatal("source-backed reasoning support is missing")
	}
	if len(model.Reasoning.Levels) != 0 || model.Reasoning.DefaultLevel != "" {
		t.Fatal("catalog invented a second MiniMax effort policy without a ladder source")
	}
}
