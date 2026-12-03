package catalog

import "testing"

func TestModelOwnsCatalogFactValidation(t *testing.T) {
	for _, model := range []Model{
		{},
		{ID: "model", Pricing: PricingSchedule{{InputPer1M: -1}}},
		{ID: "model", Reasoning: Reasoning{Levels: []string{"high"}}},
		{ID: "model", Reasoning: Reasoning{Supported: true, Levels: []string{"high", "high"}}},
		{ID: "model", Reasoning: Reasoning{Supported: true, Levels: []string{""}}},
		{ID: "model", Reasoning: Reasoning{Supported: true, Levels: []string{"high"}, DefaultLevel: "low"}},
		{ID: "model", Modalities: Modalities{Input: []Modality{"unknown"}}},
		{ID: "model", Modalities: Modalities{Output: []Modality{ModalityText, ModalityText}}},
		{ID: "model", Limits: Limits{ContextWindow: -1}},
		{ID: "model", Limits: Limits{MaxInputTokens: -1}},
		{ID: "model", Limits: Limits{MaxOutputTokens: -1}},
	} {
		if err := model.Validate(); err == nil {
			t.Errorf("invalid model admitted: %+v", model)
		}
	}
	for _, model := range []Model{
		{ID: "model"},
		{ID: "free", Pricing: PricingSchedule{{}}},
		{ID: "thinking", Reasoning: Reasoning{Supported: true}},
		{ID: "levels", Reasoning: Reasoning{Supported: true, Levels: []string{"low", "high"}}},
		{ID: "media", Modalities: Modalities{Input: []Modality{ModalityText, ModalityImage, ModalityAudio, ModalityVideo, ModalityPDF}, Output: []Modality{ModalityText}}},
	} {
		if err := model.Validate(); err != nil {
			t.Errorf("valid model rejected: %+v: %v", model, err)
		}
	}
}

func TestCatalogRejectsAmbiguousOrMalformedEmbeddedFacts(t *testing.T) {
	for _, body := range []string{
		`null`, `{}`, `{"a":null}`, `{"a":[{"id":"model","extra":true}]}`,
		`{"a":[],"a":[]}`, `{"A":[{"id":"two"}]}`, `{"a":[{"id":""}]}`,
		`{"a":[{"id":"same"},{"id":"same"}]}`, `{"a":[{"id":"z"},{"id":"a"}]}`,
		`{"a":[{"id":"model","pricing":[{}]}]}`,
	} {
		result, err := loadCatalog([]byte(body))
		if err == nil || result != nil {
			t.Errorf("invalid catalog admitted: %s: %v", body, err)
		}
	}
}
