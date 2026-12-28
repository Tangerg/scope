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
		result := must(discoveryScenario(context.Background(), 4, string(mode), findWeather))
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
	keyword toolsearch.KeywordSearcher
	result  *scenarioResult
}

func (c countingSearch) Search(ctx context.Context, query string, candidates interaction.ToolDirectory) ([]string, error) {
	c.result.finds++
	c.result.searches++
	found, err := c.keyword.Search(ctx, query, candidates)
	if err == nil && slices.Equal(found, []string{weatherTool}) {
		c.result.hits++
	}
	return found, err
}

const (
	weatherTool   = "weather_lookup"
	noMatchAnswer = "no matching tool"
	deniedAnswer  = "not authorized"
)

func discoveryScenario(ctx context.Context, size int, mode string, task catalogTask) (scenarioResult, error) {
	catalog := &catalogFixture{mode: mode, task: task}
	tools, err := catalog.tools(size)
	if err != nil {
		return catalog.result, err
	}
	runtime, err := run.New(ctx, run.Config{Build: "directory-fixture", Store: run.NewMemoryStore()})
	if err != nil {
		return catalog.result, err
	}
	defer runtime.Close(context.WithoutCancel(ctx))
	program, err := interaction.Compile(runtime.Build(), interaction.Config{
		Name:          "directory",
		Description:   "Find one weather reader.",
		Model:         interaction.CallModel(fixtureModel{Model: chat.ModelFunc(catalog.respond)}),
		Tools:         tools,
		MaxModelCalls: run.NewQuota(3),
	})
	if err != nil {
		return catalog.result, err
	}
	query, answer := "What is the weather?", weatherTool
	switch task {
	case noMatchingTool:
		query, answer = "Can you play saxophone?", noMatchAnswer
	case denyWeather:
		answer = deniedAnswer
	}
	catalog.started = time.Now()
	output, err := runtime.Run(ctx, program, interaction.Input{Messages: []chat.Message{chat.NewUserMessage(chat.NewTextPart(query))}})
	catalog.result.finished = err == nil && output.ModelResponse.Text() == answer
	return catalog.result, err
}

// catalogFixture hides the weather tool among tools that do not help, and
// answers for the model that looks for it.
type catalogFixture struct {
	mode    string
	task    catalogTask
	started time.Time
	result  scenarioResult
}

func (c *catalogFixture) tools(size int) (interaction.ToolSet, error) {
	loading := chat.ToolLoadingDeferred
	if c.mode == "eager" {
		loading = chat.ToolLoadingEager
	}
	config := interaction.ToolSetConfig{}
	for index := range size {
		name, description := fmt.Sprintf("fixture_%d", index), "Read the document assigned to this fixture."
		if index == size-1 {
			name, description = weatherTool, "Read the weather report."
		}
		executable, err := c.tool(name, description)
		if err != nil {
			return interaction.ToolSet{}, err
		}
		config.Entries = append(config.Entries, interaction.ToolEntry{Tool: executable, Loading: loading})
	}
	switch c.mode {
	case "hosted":
		config.Discovery.Mode = chat.ToolDiscoveryHosted
	case "client":
		config.Discovery.Mode = chat.ToolDiscoveryClient
		fallthrough
	case "portable":
		config.Discovery.Searcher = countingSearch{result: &c.result}
	}
	return interaction.NewToolSet(config)
}

func (c *catalogFixture) tool(name, description string) (tool.Tool, error) {
	executable, err := tool.NewFunc(tool.FuncConfig{Name: name, Description: description, Effect: tool.EffectSafe}, func(context.Context, struct{}) (string, error) {
		if c.result.executions == 0 {
			c.result.firstTool = time.Since(c.started)
		}
		c.result.executions++
		return name, nil
	})
	if err != nil || c.task != denyWeather || name != weatherTool {
		return executable, err
	}
	guard, err := tool.NewGuard(tool.GuardConfig{Authorizer: tool.AuthorizerFunc(func(context.Context, tool.Authorization) (bool, error) {
		c.result.denials++
		return false, nil
	})})
	if err != nil {
		return nil, err
	}
	return tool.Wrap(executable, guard.Call), nil
}

func (c *catalogFixture) respond(_ context.Context, request *chat.Request) (*chat.Response, error) {
	c.result.requests++
	encoded, err := jsonv2.Marshal(request)
	if err != nil {
		return nil, err
	}
	c.result.bytes += len(encoded)
	if len(request.Messages) == 1 {
		return c.look()
	}
	last := request.Messages[len(request.Messages)-1].Parts[0].ToolResult
	switch {
	case last == nil:
		return nil, errors.New("fixture expected a tool result")
	case last.ID == "find":
		return c.useDiscovery(last.Discovery)
	case c.task == denyWeather && last.IsError:
		return catalogReply(chat.NewTextPart(deniedAnswer))
	}
	text, _ := last.Output.Text()
	return catalogReply(chat.NewTextPart(text))
}

// look is the first turn of the model, in which each mode finds tools its own
// way.
func (c *catalogFixture) look() (*chat.Response, error) {
	switch c.mode {
	case "hosted":
		return c.searchHosted()
	case "eager":
		if c.task == noMatchingTool {
			return catalogReply(chat.NewTextPart(noMatchAnswer))
		}
		return propose("lookup", weatherTool, "{}"), nil
	default:
		query := `{"query":"weather"}`
		if c.task == noMatchingTool {
			query = `{"query":"play saxophone"}`
		}
		return propose("find", chat.ToolSearchName, query), nil
	}
}

func (c *catalogFixture) searchHosted() (*chat.Response, error) {
	c.result.searches++
	loaded := []string{}
	if c.task != noMatchingTool {
		loaded = append(loaded, weatherTool)
		c.result.hits++
	}
	search := chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{Provider: "fixture", Kind: chat.ToolDiscoveryCall,
		Wire: []byte(`{"type":"tool_search_call"}`)})
	output := chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{Provider: "fixture", Kind: chat.ToolDiscoveryOutput,
		ToolDiscoveryResult: chat.ToolDiscoveryResult{Loaded: loaded}, Wire: []byte(`{"type":"tool_search_output"}`)})
	if c.task == noMatchingTool {
		return catalogReply(search, output, chat.NewTextPart(noMatchAnswer))
	}
	parts := []chat.Part{search, output, chat.NewToolCallPart(chat.ToolCall{ID: "lookup", Name: weatherTool, Arguments: "{}"})}
	if c.task == callBeforeDiscovery {
		parts[1], parts[2] = parts[2], parts[1]
	}
	return chat.NewResponse(new(chat.NewAssistantMessage(parts...)), chat.FinishReasonToolCalls, nil)
}

func (c *catalogFixture) useDiscovery(discovery *chat.ToolDiscoveryResult) (*chat.Response, error) {
	if c.task == noMatchingTool && discovery != nil && len(discovery.Loaded) == 0 {
		return catalogReply(chat.NewTextPart(noMatchAnswer))
	}
	if discovery == nil || !slices.Equal(discovery.Loaded, []string{weatherTool}) {
		return nil, errors.New("search did not disclose the required identity")
	}
	return propose("lookup", weatherTool, "{}"), nil
}

func catalogReply(parts ...chat.Part) (*chat.Response, error) {
	return chat.NewResponse(new(chat.NewAssistantMessage(parts...)), chat.FinishReasonStop, nil)
}
