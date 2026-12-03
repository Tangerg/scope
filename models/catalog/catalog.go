package catalog

import (
	_ "embed"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
)

//go:embed catalog.json
var snapshot []byte

// The generator imports Model while replacing stale output. Only a catalog
// query needs the embedded snapshot to be valid.
var loadEntries = sync.OnceValue(func() map[string][]Model {
	entries, err := loadCatalog(snapshot)
	if err != nil {
		panic(err)
	}
	return entries
})

func loadCatalog(data []byte) (map[string][]Model, error) {
	var providers map[string][]Model
	if err := jsonv2.Unmarshal(data, &providers, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, fmt.Errorf("catalog: decode snapshot: %w", err)
	}
	if len(providers) == 0 {
		return nil, errors.New("catalog: snapshot has no providers")
	}
	for provider, models := range providers {
		if provider == "" || strings.ContainsFunc(provider, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') }) {
			return nil, fmt.Errorf("catalog: provider %q is not a lowercase adapter identity", provider)
		}
		if models == nil {
			return nil, fmt.Errorf("catalog: %s needs a model array", provider)
		}
		for i, model := range models {
			if err := model.Validate(); err != nil {
				return nil, fmt.Errorf("catalog: %s model %q: %w", provider, model.ID, err)
			}
			if i > 0 && models[i-1].ID >= model.ID {
				return nil, fmt.Errorf("catalog: %s model IDs must be unique and sorted at %q", provider, model.ID)
			}
		}
	}
	return providers, nil
}

// LookupModel returns the model named by a provider/model pair. The returned
// value owns its slices.
func LookupModel(provider, modelID string) (Model, bool) {
	models := loadEntries()[provider]
	index, ok := slices.BinarySearchFunc(models, modelID, func(model Model, id string) int {
		return strings.Compare(model.ID, id)
	})
	if !ok {
		return Model{}, false
	}
	return models[index].Clone(), true
}

// Models returns detached models in ID order, or nil for an unknown provider.
func Models(provider string) []Model {
	models := slices.Clone(loadEntries()[provider])
	for i := range models {
		models[i] = models[i].Clone()
	}
	return models
}
