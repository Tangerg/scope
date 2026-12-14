package catalog

import "testing"

func TestCatalogIntegrity(t *testing.T) {
	entries := loadEntries()
	if len(entries) == 0 {
		t.Fatal("catalog is empty")
	}
	for provider, models := range entries {
		if len(models) == 0 {
			t.Errorf("provider %q has no models", provider)
		}
		for _, model := range Models(provider) {
			if got, ok := LookupModel(provider, model.ID); !ok || got.ID != model.ID {
				t.Errorf("%s/%s missing from lookup", provider, model.ID)
			}
		}
	}
}
