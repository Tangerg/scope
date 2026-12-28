package openai_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/moderation"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

func moderate(t *testing.T, result string) (*moderation.Response, error) {
	t.Helper()
	server := modeltest.JSONServer(http.StatusOK, `{"results":[`+result+`]}`)
	t.Cleanup(server.Close)
	model, err := openaiprotocol.NewModerationModel(t.Context(), openaiprotocol.ModerationModelConfig{
		Provider: openaiprotocol.Provider, APIKey: "test", BaseURL: server.URL,
		DefaultOptions: moderation.Options{Model: "omni-moderation-latest"},
	})
	if err != nil {
		t.Fatal(err)
	}
	return model.Call(t.Context(), &moderation.Request{Texts: []string{"text"}})
}

func TestModerationRequiresReportedCategoryFacts(t *testing.T) {
	for _, result := range []string{
		`{}`,
		`{"categories":{"self-harm":true,"self_harm":false},"category_scores":{"self-harm":0.9,"self_harm":0}}`,
		`{"categories":{"hate":false}}`,
		`{"category_scores":{"hate":0}}`,
		`{"categories":{"hate":null},"category_scores":{"hate":0}}`,
		`{"categories":{"hate":false},"category_scores":{"hate":null}}`,
		`{"categories":{"hate":false},"category_scores":{"violence":0}}`,
	} {
		t.Run(result, func(t *testing.T) {
			if response, err := moderate(t, result); response != nil || !errors.Is(err, moderation.ErrInvalidResponse) {
				t.Fatalf("response=%v error=%v", response, err)
			}
		})
	}
}

func TestModerationPreservesReportedCategorySet(t *testing.T) {
	response, err := moderate(t, `{"categories":{"hate":false,"future/category":true},"category_scores":{"hate":0,"future/category":0.75}}`)
	if err != nil {
		t.Fatal(err)
	}
	categories := response.Outputs[0].Categories
	if len(categories) != 2 || categories["hate"] != (moderation.Verdict{Flagged: false, Score: 0}) || categories["future_category"] != (moderation.Verdict{Flagged: true, Score: 0.75}) {
		t.Fatalf("categories=%v", categories)
	}
}
