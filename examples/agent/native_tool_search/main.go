// Command native_tool_search runs a deferred tool through Anthropic hosted
// discovery or OpenAI client discovery. In the examples module, run
// go run ./agent/native_tool_search anthropic MODEL or use openai MODEL.
// The selected model must support native tool search. The host supplies
// ANTHROPIC_API_KEY or OPENAI_API_KEY.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/toolsearch"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/models/anthropic"
	"github.com/Tangerg/scope/models/openai"
	"github.com/Tangerg/scope/rag"
	ragtool "github.com/Tangerg/scope/rag/tool"
)

func main() {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: native_tool_search {anthropic|openai} MODEL")
		os.Exit(2)
	}
	provider := os.Args[1]
	var key string
	switch provider {
	case "anthropic":
		key = os.Getenv("ANTHROPIC_API_KEY")
	case "openai":
		key = os.Getenv("OPENAI_API_KEY")
	}
	answer, err := searchReports(ctx, provider, os.Args[2], key, "")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(answer)
}

func searchReports(ctx context.Context, provider, modelName, key, baseURL string) (string, error) {
	options := chat.Options{Model: modelName}
	var model chat.Model
	var discovery interaction.DiscoveryConfig
	var err error
	switch provider {
	case "anthropic":
		model, err = anthropic.NewMessages(ctx, anthropic.MessagesConfig{APIKey: key, DefaultOptions: options, BaseURL: baseURL})
		discovery.Mode = chat.ToolDiscoveryHosted
	case "openai":
		model, err = openai.NewResponses(ctx, openai.ChatModelConfig{APIKey: key, DefaultOptions: options, BaseURL: baseURL})
		discovery = interaction.DiscoveryConfig{Mode: chat.ToolDiscoveryClient, Searcher: toolsearch.KeywordSearcher{},
			Groups: []chat.ToolGroup{{Name: "reports", Description: "Report readers", Tools: []string{"lookup"}}}}
	default:
		return "", errors.New("choose anthropic or openai")
	}
	if err != nil {
		return "", err
	}
	const report = "Room B-12 seats four."
	lookup, err := ragtool.NewRetrieval(ragtool.RetrievalConfig{
		Name: "lookup", Description: "Look up reports about meeting room capacity.",
		Retriever: rag.RetrieverFunc(func(_ context.Context, query rag.Query) (rag.Candidates, error) {
			if !strings.Contains(strings.ToUpper(query.Text()), "B-12") {
				return nil, nil
			}
			return rag.Candidates{{Document: &document.Document{
				ID: "b12", Text: report, Provenance: document.NewProvenance("building/room-b12", []byte(report)),
			}, Score: 1}}, nil
		}),
	})
	if err != nil {
		return "", err
	}
	directory, err := interaction.NewToolSet(interaction.ToolSetConfig{
		Entries: []interaction.ToolEntry{{Tool: lookup, Loading: chat.ToolLoadingDeferred}}, Discovery: discovery,
	})
	if err != nil {
		return "", err
	}
	runtime, err := run.New(ctx, run.Config{Build: "native-search", Store: run.NewMemoryStore()})
	if err != nil {
		return "", err
	}
	defer runtime.Close(context.WithoutCancel(ctx))
	program, err := interaction.Compile(runtime.Build(), interaction.Config{
		Name: "reports.search", Description: "Find and read the room capacity report.",
		Model: interaction.CallModel(model), Tools: directory, MaxModelCalls: run.NewQuota(4),
	})
	if err != nil {
		return "", err
	}
	output, err := runtime.Run(ctx, program, interaction.Input{Messages: []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("Find the reports tool and read the capacity for room B-12.")),
	}})
	if err != nil {
		return "", err
	}
	return output.ModelResponse.Text(), nil
}
