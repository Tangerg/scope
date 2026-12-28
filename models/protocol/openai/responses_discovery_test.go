package openai_test

import (
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/jsonschema"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	openaiprotocol "github.com/Tangerg/scope/models/protocol/openai"
)

const (
	hostedSearch = `{"type":"tool_search_call","execution":"server","call_id":null,"status":"completed","arguments":{"paths":["reports"]}}`
	hostedLoad   = `{"type":"tool_search_output","execution":"server","call_id":null,"status":"completed","tools":[{"type":"namespace","name":"reports","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}}]}]}`
	hostedCall   = `{"type":"function_call","id":"fc_1","call_id":"call_1","name":"lookup","namespace":"reports","arguments":"{}","status":"completed"}`
)

func hostedRequest(t *testing.T) *chat.Request {
	t.Helper()
	request := newResponsesChatRequest(t)
	request.Discovery = &chat.ToolDiscovery{
		Mode:     chat.ToolDiscoveryHosted,
		Deferred: []tool.Definition{{Name: "lookup", Description: "Look up a report", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}},
		Groups:   []chat.ToolGroup{{Name: "reports", Description: "Report readers", Tools: []string{"lookup"}}},
	}
	return request
}

func hostedResponseEvents(output string) []modeltest.SSEEvent {
	return []modeltest.SSEEvent{
		{Event: "response.created", Data: `{"type":"response.created","response":{"id":"resp","model":"gpt-5.4","status":"in_progress"}}`},
		{Event: "response.output_item.done", Data: `{"type":"response.output_item.done","output_index":0,"item":` + hostedSearch + `}`},
		{Event: "response.output_item.done", Data: `{"type":"response.output_item.done","output_index":1,"item":` + output + `}`},
		{Event: "response.output_item.added", Data: `{"type":"response.output_item.added","output_index":2,"item":` + strings.Replace(hostedCall, `"completed"`, `"in_progress"`, 1) + `}`},
		{Event: "response.output_item.done", Data: `{"type":"response.output_item.done","output_index":2,"item":` + hostedCall + `}`},
		{Event: "response.completed", Data: `{"type":"response.completed","response":{"id":"resp","model":"gpt-5.4","status":"completed","output":[` + strings.Join([]string{hostedSearch, output, hostedCall}, ",") + `]}}`},
	}
}

func TestResponsesHostedSearchLoadsAndReplaysNamespacedFunction(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tools []struct {
				Type  string `json:"type"`
				Name  string `json:"name"`
				Tools []struct {
					Name         string `json:"name"`
					DeferLoading bool   `json:"defer_loading"`
				} `json:"tools"`
			} `json:"tools"`
			Input []struct {
				Type      string `json:"type"`
				Namespace string `json:"namespace"`
				CallID    string `json:"call_id"`
			} `json:"input"`
		}
		if err := jsonv2.UnmarshalRead(r.Body, &body); err != nil {
			t.Errorf("decode Responses request: %v", err)
		}
		if len(body.Tools) != 2 || body.Tools[0].Name != "reports" || len(body.Tools[0].Tools) != 1 || !body.Tools[0].Tools[0].DeferLoading || body.Tools[1].Type != "tool_search" {
			t.Errorf("invalid discovery request: %+v", body.Tools)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if calls.Add(1) == 1 {
			for _, event := range hostedResponseEvents(hostedLoad) {
				_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Event, event.Data)
			}
			return
		}
		if len(body.Input) != 5 || body.Input[1].Type != "tool_search_call" || body.Input[2].Type != "tool_search_output" || body.Input[3].Namespace != "reports" || body.Input[4].CallID != "call_1" {
			t.Errorf("lost ordered discovery replay: %+v", body.Input)
		}
		_, _ = fmt.Fprint(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp2\",\"model\":\"gpt-5.4\",\"status\":\"in_progress\"}}\n\n")
		_, _ = fmt.Fprint(w, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"output_index\":0,\"content_index\":0,\"item_id\":\"msg\",\"delta\":\"Done.\"}\n\n")
		_, _ = fmt.Fprint(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp2\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"id\":\"msg\",\"status\":\"completed\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"Done.\",\"annotations\":[]}]}]}}\n\n")
	}))
	t.Cleanup(server.Close)
	model := newResponsesModel(t, server.URL, "gpt-5.4")
	request := hostedRequest(t)
	request.Tools = nil
	response, err := model.Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	message := response.Message
	if len(message.Parts) != 3 || message.Parts[0].Kind != chat.PartDiscovery || !slices.Equal(message.Parts[1].Discovery.Loaded, []string{"lookup"}) || message.Parts[2].ToolCall.Name != "lookup" || response.FinishReason != chat.FinishReasonToolCalls {
		t.Fatalf("unexpected hosted search result %+v", response)
	}
	request.Messages = append(request.Messages, *message, chat.NewToolMessage(chat.ToolResult{ID: "call_1", Name: "lookup", Output: tool.NewTextOutput("found")}))
	response, err = model.Call(t.Context(), request)
	if err != nil || response.Text() != "Done." || calls.Load() != 2 {
		t.Fatalf("continuation failed: response=%v calls=%d err=%v", response, calls.Load(), err)
	}
}

func TestResponsesHostedSearchRejectsInventedAndPrematureFunctions(t *testing.T) {
	for _, mutate := range []func([]modeltest.SSEEvent){
		func(events []modeltest.SSEEvent) { events[2], events[3] = events[3], events[2] },
		func(events []modeltest.SSEEvent) {
			events[2].Data = strings.Replace(events[2].Data, `"type":"object"`, `"type":"array"`, 1)
		},
		func(events []modeltest.SSEEvent) {
			events[5].Data = strings.Replace(events[5].Data, `"paths":["reports"]`, `"paths":["other"]`, 1)
		},
	} {
		events := hostedResponseEvents(hostedLoad)
		mutate(events)
		server := modeltest.SSEServer(events)
		t.Cleanup(server.Close)
		result, err := newResponsesModel(t, server.URL, "gpt-5.4").Call(t.Context(), hostedRequest(t))
		if result != nil || !errors.Is(err, chat.ErrInvalidResponse) {
			t.Fatalf("invalid discovery returned %+v, %v", result, err)
		}
	}
}

func TestResponsesSameFunctionNameInTwoNamespacesResolvesExactBinding(t *testing.T) {
	request := hostedRequest(t)
	request.Tools = nil
	request.Discovery.Deferred = []tool.Definition{{Name: "report_lookup", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}, {Name: "ticket_lookup", InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}}
	request.Discovery.Groups = []chat.ToolGroup{
		{Name: "reports", Description: "Reports", Tools: []string{"report_lookup"}, Aliases: map[string]string{"report_lookup": "lookup"}},
		{Name: "tickets", Description: "Tickets", Tools: []string{"ticket_lookup"}, Aliases: map[string]string{"ticket_lookup": "lookup"}},
	}
	for _, trial := range []struct{ group, binding string }{{"reports", "report_lookup"}, {"tickets", "ticket_lookup"}} {
		events := hostedResponseEvents(strings.Replace(hostedLoad, `"name":"reports"`, fmt.Sprintf(`"name":%q`, trial.group), 1))
		for index := 3; index < len(events); index++ {
			events[index].Data = strings.ReplaceAll(events[index].Data, `"namespace":"reports"`, fmt.Sprintf(`"namespace":%q`, trial.group))
		}
		server := modeltest.SSEServer(events)
		response, err := newResponsesModel(t, server.URL, "gpt-5.4").Call(t.Context(), request)
		server.Close()
		if err != nil {
			t.Fatal(err)
		}
		calls := response.Message.ToolCalls()
		if len(calls) != 1 || calls[0].Name != trial.binding {
			t.Fatalf("group %s resolved to %+v", trial.group, calls)
		}
	}
}

func TestResponsesClientSearchPreservesCorrelationAndLoadsFrozenDefinition(t *testing.T) {
	const search = `{"type":"tool_search_call","execution":"client","id":"ts_fixture","call_id":"search_1","status":"completed","arguments":{"query":"reports"}}`
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Tools []struct {
				Type, Execution string
				Parameters      map[string]any
			}
			Input []struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				Execution string `json:"execution"`
				CallID    string `json:"call_id"`
				Tools     []struct {
					Type  string `json:"type"`
					Name  string `json:"name"`
					Tools []struct {
						Name string `json:"name"`
					} `json:"tools"`
				} `json:"tools"`
			} `json:"input"`
		}
		if err := jsonv2.UnmarshalRead(r.Body, &body, jsonv2.MatchCaseInsensitiveNames(true)); err != nil {
			t.Error(err)
		}
		if len(body.Tools) != 1 || body.Tools[0].Type != "tool_search" || body.Tools[0].Execution != "client" || body.Tools[0].Parameters["type"] != "object" {
			t.Errorf("client tool declaration = %+v", body.Tools)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp\",\"model\":\"gpt-5.4\",\"status\":\"in_progress\"}}\n\n")
		if requests.Add(1) == 1 {
			_, _ = fmt.Fprintf(w, "event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":%s}\n\n", search)
			_, _ = fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[%s]}}\n\n", search)
			return
		}
		if len(body.Input) != 3 || body.Input[1].ID != "ts_fixture" || body.Input[2].Type != "tool_search_output" || body.Input[2].CallID != "search_1" || body.Input[2].Execution != "client" {
			t.Errorf("search replay = %+v", body.Input)
		} else if selected := body.Input[2].Tools; len(selected) != 1 || selected[0].Name != "reports" || len(selected[0].Tools) != 1 || selected[0].Tools[0].Name != "lookup" {
			t.Errorf("selected tools = %+v", selected)
		}
		for _, event := range hostedResponseEvents(hostedLoad)[3:5] {
			_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event.Event, strings.Replace(event.Data, `"output_index":2`, `"output_index":0`, 1))
		}
		_, _ = fmt.Fprintf(w, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp\",\"model\":\"gpt-5.4\",\"status\":\"completed\",\"output\":[%s]}}\n\n", hostedCall)
	}))
	t.Cleanup(server.Close)
	model := newResponsesModel(t, server.URL, "gpt-5.4")
	request := hostedRequest(t)
	request.Tools = []tool.Definition{{Name: chat.ToolSearchName, InputSchema: jsonschema.MustParse([]byte(`{"type":"object","properties":{"query":{"type":"string"}}}`))}}
	request.Discovery.Mode = chat.ToolDiscoveryClient
	response, err := model.Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if calls := response.Message.ToolCalls(); len(calls) != 1 || calls[0].Name != chat.ToolSearchName || calls[0].ID != "search_1" || response.FinishReason != chat.FinishReasonToolCalls {
		t.Fatalf("normalized search = %+v", response)
	}
	request.Messages = append(request.Messages, *response.Message, chat.NewToolMessage(chat.ToolResult{
		Name: chat.ToolSearchName, ID: "search_1", Output: tool.NewTextOutput("found"), Discovery: &chat.ToolDiscoveryResult{Loaded: []string{"lookup"}},
	}))
	response, err = model.Call(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if calls := response.Message.ToolCalls(); len(calls) != 1 || calls[0].Name != "lookup" || requests.Load() != 2 {
		t.Fatalf("discovered function = %+v", calls)
	}
}

func TestResponsesReplaysASearchAfterItsToolsChanged(t *testing.T) {
	const found = `{"type":"tool_search_output","id":"found","execution":"server","call_id":null,"status":"completed","tools":[{"type":"namespace","name":"reports","tools":[{"type":"function","name":"lookup","parameters":{"type":"object"}},{"type":"function","name":"archive","parameters":{"type":"object"}}]}]}`
	loaded := chat.ToolDiscoveryResult{Loaded: []string{"lookup", "archive"}}
	archive := chat.NewToolCallPart(chat.ToolCall{ID: "call_1", Name: "archive", Arguments: "{}"})
	archived := chat.NewToolMessage(chat.ToolResult{ID: "call_1", Name: "archive", Output: tool.NewTextOutput("archived")})
	hosted := []chat.Message{chat.NewAssistantMessage(
		chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{Provider: openaiprotocol.Provider, Kind: chat.ToolDiscoveryCall, Wire: []byte(hostedSearch)}),
		chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{Provider: openaiprotocol.Provider, Kind: chat.ToolDiscoveryOutput, Wire: []byte(found), ToolDiscoveryResult: loaded}),
		archive,
	), archived}
	client := []chat.Message{
		chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "search_1", Name: chat.ToolSearchName, Arguments: "{}"})),
		chat.NewToolMessage(chat.ToolResult{ID: "search_1", Name: chat.ToolSearchName, Output: tool.NewTextOutput("lookup, archive"), Discovery: &loaded}),
		chat.NewAssistantMessage(archive), archived,
	}
	for _, row := range []struct {
		name    string
		mode    chat.ToolDiscoveryMode
		offered []string
		history []chat.Message
		want    []string
	}{
		{"hosted, unchanged", chat.ToolDiscoveryHosted, []string{"lookup", "archive"}, hosted, []string{
			"tool_search_call null", "tool_search_output null [reports.lookup reports.archive]", `function_call "call_1" reports.archive`, `function_call_output "call_1"`,
		}},
		{"hosted, one tool left", chat.ToolDiscoveryHosted, []string{"lookup"}, hosted, []string{
			"tool_search_call null", "tool_search_output null [reports.lookup]", `function_call "call_1" archive`, `function_call_output "call_1"`,
		}},
		{"hosted, search withdrawn", "", nil, hosted, []string{
			"tool_search_call null", "tool_search_output null []", `function_call "call_1" archive`, `function_call_output "call_1"`,
		}},
		{"client, one tool left", chat.ToolDiscoveryClient, []string{"lookup"}, client, []string{
			`tool_search_call "search_1"`, `tool_search_output "search_1" [reports.lookup]`, `function_call "call_1" archive`, `function_call_output "call_1"`,
		}},
		{"client, every tool left", chat.ToolDiscoveryClient, []string{"other"}, client, []string{
			`tool_search_call "search_1"`, `tool_search_output "search_1" []`, `function_call "call_1" archive`, `function_call_output "call_1"`,
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			var sent []string
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				sent = outlineResponsesInput(t, r)
				writeResponsesCompletion(w)
			}))
			t.Cleanup(server.Close)
			request := newResponsesChatRequest(t)
			request.Messages = append(request.Messages, row.history...)
			object := jsonschema.MustParse([]byte(`{"type":"object"}`))
			request.Tools = []tool.Definition{{Name: "weather", InputSchema: object}}
			if row.mode != "" {
				request.Discovery = &chat.ToolDiscovery{Mode: row.mode, Groups: []chat.ToolGroup{{Name: "reports", Description: "Report readers", Tools: row.offered}}}
				for _, name := range row.offered {
					request.Discovery.Deferred = append(request.Discovery.Deferred, tool.Definition{Name: name, InputSchema: object})
				}
			}
			if row.mode == chat.ToolDiscoveryClient {
				request.Tools = append(request.Tools, tool.Definition{Name: chat.ToolSearchName, InputSchema: object})
			}
			if _, err := newResponsesModel(t, server.URL, "gpt-5.4").Call(t.Context(), request); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(sent[1:], row.want) {
				t.Fatalf("sent %q, want %q", sent[1:], row.want)
			}
		})
	}
}

func outlineResponsesInput(t *testing.T, r *http.Request) []string {
	t.Helper()
	var body struct {
		Input []struct {
			Type      string         `json:"type"`
			CallID    jsontext.Value `json:"call_id"`
			Name      string         `json:"name"`
			Namespace string         `json:"namespace"`
			Tools     *[]struct {
				Name  string `json:"name"`
				Tools []struct {
					Name string `json:"name"`
				} `json:"tools"`
			} `json:"tools"`
		} `json:"input"`
	}
	if err := jsonv2.UnmarshalRead(r.Body, &body); err != nil {
		t.Error(err)
	}
	lines := make([]string, len(body.Input))
	for i, item := range body.Input {
		lines[i] = item.Type + " " + string(item.CallID)
		if item.Name != "" {
			lines[i] += " " + strings.TrimPrefix(item.Namespace+"."+item.Name, ".")
		}
		if item.Tools == nil {
			continue
		}
		names := []string{}
		for _, group := range *item.Tools {
			for _, member := range group.Tools {
				names = append(names, group.Name+"."+member.Name)
			}
		}
		lines[i] += fmt.Sprintf(" %v", names)
	}
	return lines
}

func TestResponsesRefusesASearchItCannotReplay(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		writeResponsesCompletion(w)
	}))
	t.Cleanup(server.Close)
	search := chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "search_1", Name: chat.ToolSearchName, Arguments: "{}"}))
	result := chat.NewToolMessage(chat.ToolResult{ID: "search_1", Name: chat.ToolSearchName, Output: tool.NewTextOutput("nothing")})
	for _, row := range []struct {
		name    string
		mode    chat.ToolDiscoveryMode
		history []chat.Message
		want    error
	}{
		{"issued by another provider", chat.ToolDiscoveryHosted, []chat.Message{chat.NewAssistantMessage(
			chat.NewToolDiscoveryPart(chat.ToolDiscoveryItem{Provider: "another", Kind: chat.ToolDiscoveryCall, Wire: []byte(hostedSearch)}),
		)}, errors.ErrUnsupported},
		{"result without a search", chat.ToolDiscoveryClient, []chat.Message{result}, chat.ErrInvalidRequest},
		{"result without a disclosure", chat.ToolDiscoveryClient, []chat.Message{search, result}, chat.ErrInvalidRequest},
		{"search without a result", chat.ToolDiscoveryClient, []chat.Message{search}, chat.ErrInvalidRequest},
	} {
		request := hostedRequest(t)
		request.Discovery.Mode = row.mode
		if row.mode == chat.ToolDiscoveryClient {
			request.Tools = []tool.Definition{{Name: chat.ToolSearchName, InputSchema: jsonschema.MustParse([]byte(`{"type":"object"}`))}}
		}
		request.Messages = append(request.Messages, row.history...)
		if _, err := newResponsesModel(t, server.URL, "gpt-5.4").Call(t.Context(), request); !errors.Is(err, row.want) {
			t.Errorf("%s: %v, want %v", row.name, err, row.want)
		}
	}
	if sent := requests.Load(); sent != 0 {
		t.Fatalf("sent %d requests the API cannot accept", sent)
	}
}

func TestResponsesNamedChoiceRejectsUnrepresentableNativeTools(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(server.Close)
	model := newResponsesModel(t, server.URL, "gpt-5.4")
	request := hostedRequest(t)
	request.Tools = []tool.Definition{{Name: chat.ToolSearchName, InputSchema: jsonschema.MustParse([]byte(`{"type":"object","properties":{"query":{"type":"string"}}}`))}}
	request.Discovery.Mode = chat.ToolDiscoveryClient
	request.ToolChoice = &chat.ToolChoice{Mode: chat.ToolChoiceNamed, Name: chat.ToolSearchName}
	if _, err := model.Call(t.Context(), request); !errors.Is(err, errors.ErrUnsupported) || requests.Load() != 0 {
		t.Fatalf("forced native search = %v, sent %d requests", err, requests.Load())
	}
}
