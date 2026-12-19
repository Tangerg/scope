package catalog_test

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/models/catalog"
)

func approximately(a, b float64) bool { return math.Abs(a-b) < 1e-9 }

func TestModelWireAdmission(t *testing.T) {
	model := catalog.Model{ID: "original"}
	for _, wire := range []string{`{}`, `{"id":""}`, `{"id":"a","limits":{"context_window":-1}}`, `{"id":"a","modalities":{"input":["other"]}}`, `{"id":"a","unknown":true}`} {
		if err := jsonv2.Unmarshal([]byte(wire), &model); err == nil || model.ID != "original" {
			t.Fatalf("model after %s = %+v, %v", wire, model, err)
		}
	}
	if _, err := jsonv2.Marshal(catalog.Model{}); err == nil {
		t.Error("encoded a model without an ID")
	}
	if err := jsonv2.Unmarshal([]byte(`{"id":"next"}`), &model); err != nil || model.ID != "next" {
		t.Fatalf("model = %+v, %v", model, err)
	}
}

func TestPricingCost(t *testing.T) {
	pricing := catalog.Pricing{InputPer1M: 3, OutputPer1M: 15, CacheReadPer1M: new(0.3), CacheWritePer1M: new(3.75)}
	cases := []struct {
		name  string
		usage chat.Usage
		want  float64
	}{
		{name: "no cache", usage: chat.Usage{InputTokens: 1000, OutputTokens: 500}, want: 0.0105},
		{
			name: "cache read and write",
			usage: chat.Usage{
				InputTokens: 1000, OutputTokens: 500,
				CacheReadInputTokens: new(int64(800)), CacheWriteInputTokens: new(int64(100)),
			},
			want: 0.008415,
		},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got, err := pricing.Cost(test.usage); err != nil || !approximately(got, test.want) {
				t.Fatalf("Cost = %v, want %v", got, test.want)
			}
		})
	}
	if got, err := (catalog.Pricing{}).Cost(chat.Usage{InputTokens: 1000}); err != nil || got != 0 {
		t.Fatalf("zero Pricing cost = %v", got)
	}
}

func TestPricingCacheFallbackAndBands(t *testing.T) {
	pricing := catalog.Pricing{InputPer1M: 2, OutputPer1M: 8}
	usage := chat.Usage{InputTokens: 1000, CacheReadInputTokens: new(int64(400))}
	if got, err := pricing.Cost(usage); err != nil || !approximately(got, 0.002) {
		t.Fatalf("cache fallback cost = %v", got)
	}

	bands := catalog.PricingSchedule{
		{InputPer1M: 1.25, OutputPer1M: 10},
		{Threshold: 200_000, InputPer1M: 2.5, OutputPer1M: 15},
	}
	below, belowErr := bands.Cost(chat.Usage{InputTokens: 100_000, OutputTokens: 10_000})
	above, aboveErr := bands.Cost(chat.Usage{InputTokens: 250_000, OutputTokens: 10_000})
	if belowErr != nil || aboveErr != nil || !approximately(below, 0.225) || !approximately(above, 0.775) {
		t.Fatalf("tier costs = %v, %v", below, above)
	}
	if got, err := (catalog.PricingSchedule{}).Cost(chat.Usage{InputTokens: 1000}); !errors.Is(err, catalog.ErrUnknownPricing) || got != 0 {
		t.Fatalf("empty schedule cost = %v", got)
	}
}

func TestZeroValueReporting(t *testing.T) {
	if !(catalog.Model{}).IsZero() || !(catalog.Limits{}).IsZero() || !(catalog.Modalities{}).IsZero() {
		t.Fatal("a zero value reported non-zero")
	}
	if (catalog.Model{ID: "x"}).IsZero() {
		t.Fatal("Model with an ID reported zero")
	}
	if (catalog.Model{Limits: catalog.Limits{ContextWindow: 1}}).IsZero() {
		t.Fatal("Model carrying limits reported zero")
	}
	if (catalog.Model{Modalities: catalog.Modalities{Input: []catalog.Modality{catalog.ModalityText}}}).IsZero() {
		t.Fatal("Model carrying modalities reported zero")
	}
	if (catalog.Limits{MaxOutputTokens: 1}).IsZero() {
		t.Fatal("populated Limits reported zero")
	}
	if (catalog.Modalities{Output: []catalog.Modality{catalog.ModalityText}}).IsZero() {
		t.Fatal("populated Modalities reported zero")
	}
}

func TestCapabilities(t *testing.T) {
	modalities := catalog.Modalities{
		Input:  []catalog.Modality{catalog.ModalityText, catalog.ModalityImage, catalog.ModalityPDF},
		Output: []catalog.Modality{catalog.ModalityText},
	}
	if !modalities.AcceptsInput(catalog.ModalityImage) || modalities.AcceptsInput(catalog.ModalityAudio) {
		t.Fatal("AcceptsInput mismatch")
	}
	if !modalities.EmitsOutput(catalog.ModalityText) || modalities.EmitsOutput(catalog.ModalityImage) {
		t.Fatal("EmitsOutput mismatch")
	}
	if (catalog.Reasoning{Supported: true}).IsZero() {
		t.Fatal("supported reasoning reported zero")
	}
}

func TestPricingKeepsExactThresholdsAcrossCatalogTransport(t *testing.T) {
	const threshold = 9007199254740993
	model := catalog.Model{ID: "model", Pricing: catalog.PricingSchedule{{}, {Threshold: threshold}}}
	raw, err := jsonv2.Marshal(model, jsontext.CanonicalizeRawInts(true), jsonv2.OmitZeroStructFields(true))
	if err != nil {
		t.Fatal(err)
	}
	var restored catalog.Model
	if err := jsonv2.Unmarshal(raw, &restored); err != nil || len(restored.Pricing) != 2 || restored.Pricing[1].Threshold != threshold {
		t.Fatalf("changed pricing boundary: %s, %v", raw, err)
	}
}
