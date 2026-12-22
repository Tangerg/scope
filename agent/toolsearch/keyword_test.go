package toolsearch_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/toolsearch"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

func TestKeywordRanksDeterministically(t *testing.T) {
	search, err := toolsearch.NewKeywordSearcher(toolsearch.KeywordSearcherConfig{Limit: 2})
	if err != nil {
		t.Fatal(err)
	}
	candidates := exampleValue(interaction.NewToolDirectory([]interaction.ToolCandidate{
		{Name: "z_location", Description: "Find weather reports"},
		{Name: "lookup_weather", Description: "Find recent reports"},
		{Name: "a_location", Description: "Find weather reports"},
		{Name: "summarize_note", Description: "Summarize a note"},
	}))
	hits, err := search.Search(t.Context(), "WEATHER, weather", candidates)
	if err != nil || !slices.Equal(hits, []string{"lookup_weather", "a_location"}) {
		t.Fatalf("search: %v, %v", hits, err)
	}
	if hits, err := search.Search(t.Context(), "absent", candidates); err != nil || len(hits) != 0 {
		t.Fatalf("search miss: %v, %v", hits, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := search.Search(ctx, "weather", candidates); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled search: %v", err)
	}
	if _, err := toolsearch.NewKeywordSearcher(toolsearch.KeywordSearcherConfig{Limit: -1}); err == nil {
		t.Fatal("negative result limit was accepted")
	}
}

func TestKeywordIndexCanBeEvictedIndependentlyOfItsCatalog(t *testing.T) {
	searcher := exampleValue(toolsearch.NewKeywordSearcher(toolsearch.KeywordSearcherConfig{CacheIndex: true}))
	source := []interaction.ToolCandidate{{Name: "lookup_weather", Description: "Read a report"}}
	directory := exampleValue(interaction.NewToolDirectory(source))
	for range 2 {
		got, err := searcher.Search(t.Context(), "weather", directory)
		if err != nil || !slices.Equal(got, []string{"lookup_weather"}) {
			t.Fatalf("cached search = %v, %v", got, err)
		}
	}
	searcher.ClearIndex()
	if got, err := searcher.Search(t.Context(), "weather", directory); err != nil || len(got) != 1 {
		t.Fatalf("rebuilt search = %v, %v", got, err)
	}
	source[0].Name = "purchase"
	if got, err := searcher.Search(t.Context(), "weather", directory); err != nil || !slices.Equal(got, []string{"lookup_weather"}) {
		t.Fatalf("caller mutation changed the index: %v, %v", got, err)
	}
	directory = exampleValue(interaction.NewToolDirectory(source))
	if got, err := searcher.Search(t.Context(), "weather", directory); err != nil || len(got) != 0 {
		t.Fatalf("stale index hit = %v, %v", got, err)
	}
	toolsearch.KeywordSearcher{}.ClearIndex()
}

func Example() {
	ctx := context.Background()
	lookup := exampleValue(tool.NewFunc(tool.FuncConfig{Name: "weather.lookup", Description: "Read a local weather report", Effect: tool.EffectSafe},
		func(_ context.Context, _ struct{}) (string, error) { return "sunny", nil }))
	searcher := exampleValue(toolsearch.NewKeywordSearcher(toolsearch.KeywordSearcherConfig{}))
	tools := exampleValue(interaction.NewToolSet(interaction.ToolSetConfig{
		Entries:   []interaction.ToolEntry{{Tool: lookup, Loading: chat.ToolLoadingDeferred}},
		Discovery: interaction.DiscoveryConfig{Searcher: searcher},
	}))
	runtime := exampleValue(run.New(ctx, run.Config{Build: "example.toolsearch", Store: run.NewMemoryStore()}))
	defer func() {
		if err := runtime.Close(ctx); err != nil {
			panic(err)
		}
	}()
	model := chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		if len(request.Messages) == 1 {
			if len(request.Tools) != 1 || request.Tools[0].Name != "tool_search" {
				return nil, errors.New("unexpected initial tool offering")
			}
			return propose("search", "tool_search", `{"query":"weather"}`), nil
		}
		last := request.Messages[len(request.Messages)-1].Parts[0].ToolResult
		if last.ID == "search" {
			if !slices.ContainsFunc(request.Tools, func(definition tool.Definition) bool { return definition.Name == "weather_lookup" }) {
				return nil, errors.New("matching tool was not offered")
			}
			return propose("lookup", "weather_lookup", `{}`), nil
		}
		text, _ := last.Output.Text()
		message := chat.NewAssistantMessage(chat.NewTextPart(text))
		return chat.NewResponse(&message, chat.FinishReasonStop, nil)
	})
	program := exampleValue(interaction.Compile(runtime.Build(), interaction.Config{
		Name: "example.toolsearch", Description: "Find and run the weather reader.",
		Model: interaction.CallModel(model), Tools: tools, MaxModelCalls: run.NewQuota(3),
	}))
	output := exampleValue(runtime.Run(ctx, program, interaction.Input{Messages: []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("What is the weather?")),
	}}))
	fmt.Println(output.ModelResponse.Text())
	// Output: sunny
}

func propose(id, name, arguments string) *chat.Response {
	message := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: id, Name: name, Arguments: arguments}))
	return exampleValue(chat.NewResponse(&message, chat.FinishReasonToolCalls, nil))
}

func exampleValue[T any](value T, err error) T {
	if err != nil {
		panic(err)
	}
	return value
}

func TestKeywordRanksEachWordOncePerTool(t *testing.T) {
	candidates := exampleValue(interaction.NewToolDirectory([]interaction.ToolCandidate{
		{Name: "z_rain_rain", Description: "rain RAIN"},
		{Name: "b_rain", Description: "Météo"},
		{Name: "a", Description: "rain rain MÉTÉO"},
		{Name: "c", Description: "rain"},
	}))
	for _, cached := range []bool{false, true} {
		search := exampleValue(toolsearch.NewKeywordSearcher(toolsearch.KeywordSearcherConfig{CacheIndex: cached}))
		for _, query := range []string{"rain Météo", "rain RAIN, météo météo"} {
			got, err := search.Search(t.Context(), query, candidates)
			if err != nil || !slices.Equal(got, []string{"b_rain", "a", "z_rain_rain", "c"}) {
				t.Fatalf("cache=%v query=%q hits=%v err=%v", cached, query, got, err)
			}
		}
	}
}
