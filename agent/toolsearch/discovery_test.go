package toolsearch_test

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/toolsearch"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

type fixtureModel struct {
	chat.Model
}

func (fixtureModel) SupportsToolDiscovery(mode chat.ToolDiscoveryMode) bool {
	return mode == chat.ToolDiscoveryHosted || mode == chat.ToolDiscoveryClient
}

func Example_native() {
	for _, mode := range []chat.ToolDiscoveryMode{chat.ToolDiscoveryHosted, chat.ToolDiscoveryClient} {
		result := exampleValue(discoveryScenario(context.Background(), 4, string(mode), findWeather))
		fmt.Println(mode, result.finished, result.finds, result.executions)
	}
	// Output:
	// hosted true 0 1
	// client true 1 1
}

func TestHostedDiscoveryChecksEveryProposalBeforeDispatch(t *testing.T) {
	result, err := discoveryScenario(t.Context(), 4, string(chat.ToolDiscoveryHosted), callBeforeDiscovery)
	if err != nil || result.executions != 0 || result.finished {
		t.Fatalf("premature tool became executable: %+v, %v", result, err)
	}
}

func TestCatalogHandlesEmptySearchAndAuthorizationDenial(t *testing.T) {
	for _, mode := range []string{"eager", "portable", "hosted", "client"} {
		t.Run(mode, func(t *testing.T) {
			searchRounds := 1
			if mode == "eager" {
				searchRounds = 0
			}
			empty, err := discoveryScenario(t.Context(), 20, mode, noMatchingTool)
			if err != nil || !empty.finished || empty.executions != 0 || empty.searches != searchRounds || empty.hits != 0 {
				t.Fatalf("empty catalog result = %+v, %v", empty, err)
			}
			denied, err := discoveryScenario(t.Context(), 20, mode, denyWeather)
			if err != nil || !denied.finished || denied.executions != 0 || denied.denials != 1 || denied.searches != searchRounds || denied.hits != searchRounds {
				t.Fatalf("denied tool result = %+v, %v", denied, err)
			}
		})
	}
}

// BenchmarkCatalog compares four real Interaction shapes using deterministic
// responses. It measures local execution and Core request bytes. Provider
// prefill tokens and remote latency require a separate live run.
func BenchmarkCatalog(b *testing.B) {
	for _, size := range []int{20, 100, 500} {
		for _, mode := range []string{"eager", "portable", "hosted", "client"} {
			b.Run(fmt.Sprintf("%d/%s", size, mode), func(b *testing.B) {
				var requests, bytes, searches, finds, hits, correct int
				var firstTool time.Duration
				for b.Loop() {
					result, err := discoveryScenario(b.Context(), size, mode, findWeather)
					if err != nil {
						b.Fatal(err)
					}
					requests += result.requests
					bytes += result.bytes
					searches += result.searches
					finds += result.finds
					hits += result.hits
					firstTool += result.firstTool
					if result.finished && result.executions == 1 {
						correct++
					}
				}
				count := float64(b.N)
				b.ReportMetric(float64(requests)/count, "requests/op")
				b.ReportMetric(float64(bytes)/count, "request-B/op")
				b.ReportMetric(float64(searches)/count, "search-rounds/op")
				b.ReportMetric(float64(finds)/count, "local-search/op")
				if searches != 0 {
					b.ReportMetric(float64(hits)*100/float64(searches), "fixture-search-hit-%")
				}
				b.ReportMetric(float64(correct)*100/count, "fixture-correct-%")
				b.ReportMetric(float64(firstTool.Nanoseconds())/count, "first-tool-ns/op")
			})
		}
	}
}

type scenarioResult struct {
	requests, bytes, finds, searches, hits, executions, denials int
	finished                                                    bool
	firstTool                                                   time.Duration
}

type catalogTask uint8

const (
	findWeather catalogTask = iota
	callBeforeDiscovery
	noMatchingTool
	denyWeather
)

type countingSearch struct {
	keyword toolsearch.Keyword
	result  *scenarioResult
}

func (c countingSearch) Search(ctx context.Context, query string, candidates []interaction.ToolCandidate) ([]string, error) {
	c.result.finds++
	c.result.searches++
	found, err := c.keyword.Search(ctx, query, candidates)
	if err == nil && slices.Equal(found, []string{"weather_lookup"}) {
		c.result.hits++
	}
	return found, err
}

func discoveryScenario(ctx context.Context, size int, mode string, task catalogTask) (scenarioResult, error) {
	var result scenarioResult
	var started time.Time
	loading := chat.ToolLoadingDeferred
	if mode == "eager" {
		loading = chat.ToolLoadingEager
	}
	config := interaction.ToolSetConfig{}
	for index := range size {
		name, description := fmt.Sprintf("fixture_%d", index), "Read the document assigned to this fixture."
		if index == size-1 {
			name, description = "weather_lookup", "Read the weather report."
		}
		executable, err := tool.NewFunc(tool.FuncConfig{Name: name, Description: description, Effect: tool.EffectSafe}, func(context.Context, struct{}) (string, error) {
			if result.executions == 0 {
				result.firstTool = time.Since(started)
			}
			result.executions++
			return name, nil
		})
		if err != nil {
			return result, err
		}
		entry := interaction.ToolEntry{Tool: executable, Loading: loading}
		if task == denyWeather && name == "weather_lookup" {
			guard, guardErr := tool.NewGuard(tool.GuardConfig{Authorizer: tool.AuthorizerFunc(func(context.Context, tool.Authorization) (bool, error) {
				result.denials++
				return false, nil
			})})
			if guardErr != nil {
				return result, guardErr
			}
			entry.Tool = tool.Wrap(executable, guard.Call)
		}
		config.Entries = append(config.Entries, entry)
	}
	switch mode {
	case "hosted":
		config.Discovery.Mode = chat.ToolDiscoveryHosted
	case "client":
		config.Discovery.Mode = chat.ToolDiscoveryClient
		fallthrough
	case "portable":
		config.Discovery.Searcher = countingSearch{result: &result}
	}
	tools, err := interaction.NewToolSet(config)
	if err != nil {
		return result, err
	}
	model := fixtureModel{Model: chat.ModelFunc(func(_ context.Context, request *chat.Request) (*chat.Response, error) {
		result.requests++
		encoded, encodeErr := jsonv2.Marshal(request)
		if encodeErr != nil {
			return nil, encodeErr
		}
		result.bytes += len(encoded)
		if len(request.Messages) == 1 {
			switch mode {
			case "hosted":
				result.searches++
				search := chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{Provider: "fixture", Kind: chat.ToolDiscoveryCall,
					Wire: []byte(`{"type":"tool_search_call"}`)})
				loaded := []string{}
				if task != noMatchingTool {
					loaded = append(loaded, "weather_lookup")
					result.hits++
				}
				item := chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{Provider: "fixture", Kind: chat.ToolDiscoveryOutput,
					ToolDiscoveryResult: chat.ToolDiscoveryResult{Loaded: loaded}, Wire: []byte(`{"type":"tool_search_output"}`)})
				if task == noMatchingTool {
					return catalogReply(search, item, chat.NewTextPart("no matching tool"))
				}
				call := chat.NewToolCallPart(chat.ToolCall{ID: "lookup", Name: "weather_lookup", Arguments: "{}"})
				parts := []chat.Part{search, item, call}
				if task == callBeforeDiscovery {
					parts[1], parts[2] = parts[2], parts[1]
				}
				return chat.NewResponse(&chat.Output{Message: new(chat.NewAssistantMessage(parts...)), FinishReason: chat.FinishReasonToolCalls}, nil)
			case "eager":
				if task == noMatchingTool {
					return catalogReply(chat.NewTextPart("no matching tool"))
				}
				return propose("lookup", "weather_lookup", "{}"), nil
			default:
				if task == noMatchingTool {
					return propose("find", chat.ToolSearchName, `{"query":"play saxophone"}`), nil
				}
				return propose("find", chat.ToolSearchName, `{"query":"weather"}`), nil
			}
		}
		last := request.Messages[len(request.Messages)-1].Parts[0].ToolResult
		if last == nil {
			return nil, errors.New("fixture expected a tool result")
		}
		if last.ID == "find" {
			if task == noMatchingTool && last.Discovery != nil && len(last.Discovery.Loaded) == 0 {
				return catalogReply(chat.NewTextPart("no matching tool"))
			}
			if last.Discovery == nil || !slices.Equal(last.Discovery.Loaded, []string{"weather_lookup"}) {
				return nil, errors.New("search did not disclose the required identity")
			}
			return propose("lookup", "weather_lookup", "{}"), nil
		}
		if task == denyWeather && last.IsError {
			return catalogReply(chat.NewTextPart("not authorized"))
		}
		text, _ := last.Output.Text()
		return catalogReply(chat.NewTextPart(text))
	})}
	runtime, err := run.New(ctx, run.Config{Build: "directory-fixture", Store: run.NewMemoryStore()})
	if err != nil {
		return result, err
	}
	defer runtime.Close(context.WithoutCancel(ctx))
	program, err := interaction.Compile(runtime.Compiler(), interaction.Config{Name: "directory", Description: "Find one weather reader.", Model: interaction.CallModel(model), Tools: tools, MaxModelCalls: run.NewQuota(3)})
	if err != nil {
		return result, err
	}
	started = time.Now()
	query, answer := "What is the weather?", "weather_lookup"
	switch task {
	case noMatchingTool:
		query, answer = "Can you play saxophone?", "no matching tool"
	case denyWeather:
		answer = "not authorized"
	}
	output, err := runtime.Run(ctx, program, interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart(query))}})
	result.finished = err == nil && output.ModelResponse.Text() == answer
	return result, err
}

func catalogReply(parts ...chat.Part) (*chat.Response, error) {
	return chat.NewResponse(&chat.Output{Message: new(chat.NewAssistantMessage(parts...)), FinishReason: chat.FinishReasonStop}, nil)
}
