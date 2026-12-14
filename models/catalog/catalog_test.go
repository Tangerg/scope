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
	info.Pricing[0].InputPer1M = -1
	if again, _ := catalog.LookupModel("anthropic", "claude-opus-5"); again.Pricing[0].InputPer1M == -1 {
		t.Fatal("editing returned pricing changed the catalog")
	}
	if _, ok := catalog.LookupModel("anthropic", "no-such-model"); ok {
		t.Fatal("unknown model must report ok=false")
	}
	if _, ok := catalog.LookupModel("does-not-exist", "claude-opus-5"); ok {
		t.Fatal("unknown provider must report ok=false")
	}
}
