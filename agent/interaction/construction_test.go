package interaction

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"slices"
	"testing"

	"github.com/Tangerg/scope/agent/internal/conformancetest"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
)

type delegateValue struct {
	Value int `json:"value"`
}

func compiledDelegate(t testing.TB, build run.Build, name string, transform workflow.TransformFunc[delegateValue, delegateValue]) Delegate {
	t.Helper()
	stage, err := workflow.Transform("apply", transform)
	if err != nil {
		t.Fatal(err)
	}
	program, err := workflow.Compile[delegateValue, delegateValue](build, workflow.Config{Name: "test." + name, Description: "Run a typed delegate operation.", Revision: "delegate-operation", Stages: []workflow.Stage{stage}})
	if err != nil {
		t.Fatal(err)
	}
	delegate, err := NewDelegate(DelegateConfig{Name: name, Description: "Apply the declared operation.", Child: run.ChildBinding{Program: program.Erase()}})
	if err != nil {
		t.Fatal(err)
	}
	return delegate
}

func TestCompileRejectsIncompleteOrContradictoryAuthority(t *testing.T) {
	build := conformancetest.Build
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) { return finalResponse("unused"), nil })
	streamer := chat.StreamerFunc(func(context.Context, *chat.Request) iter.Seq2[*chat.ResponseDelta, error] { return nil })
	for _, row := range []struct {
		name   string
		change func(*Config)
	}{
		{"revision without callbacks", func(config *Config) { config.Revision = "model" }},
		{"callbacks without revision", func(config *Config) {
			config.ContextPolicy = func(request *chat.Request) ([]chat.Message, error) { return request.Messages, nil }
		}},
		{"invalid name", func(config *Config) { config.Name = "Invalid Name" }},
		{"empty description", func(config *Config) { config.Description = "" }},
		{"missing model", func(config *Config) { config.Model = nil }},
		{"typed nil model", func(config *Config) { config.Model = CallModel(chat.ModelFunc(nil)) }},
		{"typed nil streamer", func(config *Config) { config.Model = StreamModel(StreamModelConfig{Streamer: chat.StreamerFunc(nil)}) }},
		{"typed nil preparer", func(config *Config) { config.ContextPreparer = ContextPreparerFunc(nil) }},
		{"trigger without preparer", func(config *Config) {
			config.Revision, config.PreparationTrigger = "trigger", func(uint64, *chat.Request) bool { return true }
		}},
		{"negative response bound", func(config *Config) { config.MaxResponseBytes = -1 }},
		{"oversized response bound", func(config *Config) { config.MaxResponseBytes = run.MaxPayloadBytes + 1 }},
		{"response bound below any response", func(config *Config) { config.MaxResponseBytes = 1 }},
		{"zero model admission", func(config *Config) { config.MaxModelCalls = run.NewQuota(0) }},
		{"negative stream bound", func(config *Config) {
			config.Model = StreamModel(StreamModelConfig{Streamer: streamer, MaxStreamBytes: -1})
		}},
	} {
		t.Run(row.name, func(t *testing.T) {
			config := Config{Name: "test.valid", Description: "Validate compilation boundaries.", Model: CallModel(model)}
			row.change(&config)
			program, err := Compile(build, config)
			if err == nil || program.Valid() {
				t.Fatalf("invalid configuration admitted: %+v", program)
			}
		})
	}
	if program, err := Compile("", Config{Name: "test.valid", Description: "Require build identity.", Model: CallModel(model)}); err == nil || program.Valid() {
		t.Fatal("compilation succeeded without a Build")
	}
}

func TestProgramIdentityCoversWhatSchedulesItsCalls(t *testing.T) {
	model := chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) { return finalResponse("unused"), nil })
	echo := scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }}
	delegate := compiledDelegate(t, conformancetest.Build, "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	granted := must(NewDelegate(DelegateConfig{Name: "worker", Description: "Apply the declared operation.", Child: run.ChildBinding{Program: delegate.child.Program, Budget: run.Budget{Steps: run.NewQuota(9)}}}))
	compiled := func(change func(*ToolSetConfig)) run.ProgramRef {
		config := ToolSetConfig{Revision: "echo", Entries: []ToolEntry{{Tool: echo}, {Delegate: delegate}}}
		change(&config)
		return must(Compile(conformancetest.Build, Config{Name: "test.identity", Description: "Identify the declared calls.", Model: CallModel(model), Tools: must(NewToolSet(config))})).Ref()
	}
	original := compiled(func(*ToolSetConfig) {})
	if original != compiled(func(*ToolSetConfig) {}) {
		t.Fatal("compiling one declaration twice changed its reference")
	}
	for name, change := range map[string]func(*ToolSetConfig){
		"tool limit":      func(config *ToolSetConfig) { config.MaxConcurrentCalls = 2 },
		"delegate limit":  func(config *ToolSetConfig) { config.MaxConcurrentDelegates = run.NewQuota(2) },
		"delegate budget": func(config *ToolSetConfig) { config.Entries[1].Delegate = granted },
		"offered order":   func(config *ToolSetConfig) { slices.Reverse(config.Entries) },
	} {
		if compiled(change) == original {
			t.Errorf("changing the %s kept the Program's reference", name)
		}
	}
}

type capabilityPanicTool struct {
	mode string
}

func (c capabilityPanicTool) Definition() tool.Definition {
	return tool.Definition{Name: "panic", Description: "Expose an invalid capability declaration.", InputSchema: jsonschema.MustParse(json.RawMessage(objectToolSchema))}
}

func (c capabilityPanicTool) Call(context.Context, tool.Invocation) (tool.Result, error) {
	return tool.Result{}, errors.New("must not run")
}

func (c capabilityPanicTool) ReturnsDirectResult() bool {
	if c.mode == "direct" {
		panic("invalid direct-result declaration")
	}
	return false
}

func (c capabilityPanicTool) ConcurrencyPolicy() func(tool.Invocation) (string, bool) {
	if c.mode == "concurrent" {
		panic("invalid concurrency declaration")
	}
	return nil
}

func (c capabilityPanicTool) InputValidator() func([]byte) error { return nil }

func TestToolSetRejectsMissingBindingsAndCapabilityDefects(t *testing.T) {
	executable := scriptTool{name: "echo"}
	delegate := compiledDelegate(t, conformancetest.Build, "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	for _, config := range []ToolSetConfig{
		{}, {Revision: "empty"},
		{Revision: "no concurrency policy", Entries: []ToolEntry{{Tool: executable}}},
		{Entries: []ToolEntry{{Tool: scriptTool{name: "echo", classify: func(tool.Invocation) (string, bool) { return "", true }}}}},
		{Entries: []ToolEntry{{}}},
		{Entries: []ToolEntry{{Loading: chat.ToolLoadingDeferred}}},
		{Entries: []ToolEntry{{Tool: executable, Loading: chat.ToolLoadingDeferred + 1}}},
		{Entries: []ToolEntry{{Tool: scriptTool{name: "工具"}}}},
		{Entries: []ToolEntry{{Tool: executable}, {Tool: executable, Loading: chat.ToolLoadingDeferred}}},
		{Entries: []ToolEntry{{Tool: capabilityPanicTool{mode: "direct"}}}},
		{Entries: []ToolEntry{{Tool: capabilityPanicTool{mode: "concurrent"}}}},
		{Entries: []ToolEntry{{Tool: decoratedTool{Tool: capabilityPanicTool{mode: "direct"}}}}},
		{Entries: []ToolEntry{{Tool: executable}}, MaxConcurrentCalls: -1},
		{Entries: []ToolEntry{{Delegate: delegate}}, MaxConcurrentDelegates: run.NewQuota(0)},
		{Entries: []ToolEntry{{Tool: executable, Delegate: delegate}}},
		{Entries: []ToolEntry{{Delegate: delegate}, {Delegate: delegate, Loading: chat.ToolLoadingDeferred}}},
		{Entries: []ToolEntry{{Tool: scriptTool{name: "worker"}}, {Delegate: delegate}}},
	} {
		if set, err := NewToolSet(config); !errors.Is(err, ErrInvalidToolSet) || set.Valid() {
			t.Fatalf("invalid tool declaration admitted: %+v, %v", config, err)
		}
	}
	if (ToolSet{}).Valid() {
		t.Fatal("zero tool set reports executable authority")
	}
}

type decoratedTool struct{ tool.Tool }

func (d decoratedTool) Unwrap() tool.Tool { return d.Tool }

type exclusiveTool struct{ tool.Tool }

func (e exclusiveTool) Unwrap() tool.Tool { return e.Tool }

func (exclusiveTool) ConcurrencyPolicy() func(tool.Invocation) (string, bool) { return nil }

func TestToolSetReadsDeclarationsThroughDecorators(t *testing.T) {
	inner := scriptTool{name: "echo", direct: true, discover: discoveryFromSearch, classify: func(tool.Invocation) (string, bool) { return "", true }}
	forward := func(next tool.Caller) tool.Caller { return next }
	for _, test := range []struct {
		name       string
		executable tool.Tool
		concurrent bool
	}{
		{"tool.Wrap", tool.Wrap(inner, forward), true},
		{"host decorator", decoratedTool{Tool: inner}, true},
		{"overriding decorator", tool.Wrap(exclusiveTool{Tool: inner}, forward), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			config := ToolSetConfig{Entries: []ToolEntry{{Tool: test.executable}}}
			if test.concurrent {
				config.Revision = "decorated"
			}
			set, err := NewToolSet(config)
			if err != nil {
				t.Fatal(err)
			}
			entry := set.manifest().entries["echo"]
			if !entry.returnsDirectResult || (entry.concurrent != nil) != test.concurrent || entry.project == nil {
				t.Fatalf("declarations lost: direct=%v concurrent=%v advertises=%v", entry.returnsDirectResult, entry.concurrent != nil, entry.project != nil)
			}
		})
	}
}

func TestDelegateConstructionAndOutputAdmissionUseTheBoundContract(t *testing.T) {
	delegate := compiledDelegate(t, conformancetest.Build, "worker", func(value delegateValue) (delegateValue, error) { return value, nil })
	for _, config := range []DelegateConfig{
		{}, {Name: "worker", Description: "Missing child."},
		{Name: "Invalid Name", Description: "Invalid model name.", Child: delegate.child},
		{Name: "worker", Child: delegate.child},
	} {
		if value, err := NewDelegate(config); !errors.Is(err, ErrInvalidDelegate) || value.Valid() {
			t.Fatal("invalid delegate admitted", value, err)
		}
	}
	d := must(newDefinition(Config{Name: "test.artifact", Description: "Check delegated artifacts.", Tools: delegateSetTest(t, delegate)}))
	for _, output := range []run.Payload{{}, must(run.EncodePayload("wrong shape"))} {
		record := artifactRecord{ModelCallSequence: 1, ToolCallID: "answer", DelegateName: "worker", Output: output}
		if err := record.validate(d, 1); err == nil {
			t.Fatal("delegate output contract was bypassed")
		}
	}
	if err := delegate.validateResultOutput(tool.NewTextOutput("untyped")); err == nil {
		t.Fatal("unstructured delegate output admitted")
	}
	if _, err := delegate.childSpec(1, chat.ToolCall{ID: "bad", Name: "worker", Arguments: `{`}); err == nil {
		t.Fatal("malformed delegate arguments admitted")
	}
}

func TestMalformedDispatcherProtocolsFailAtTheCommittedBoundary(t *testing.T) {
	definition := must(newDefinition(Config{Name: "test.rejection", Description: "Reject malformed dispatch requests."}))
	dispatcher := must(newDispatcher(definition, Config{Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		t.Error("malformed request invoked a model")
		return nil, errors.New("must not run")
	}))}))
	for _, payload := range []string{`{}`, `{"model_call":{}}`, `{"tool_call":{"call":{"id":"call","name":"absent","arguments":"{}"}}}`, `{"prepare_context":{"model_call_sequence":1,"request":{"messages":[{"role":"user","parts":[{"kind":"text","text":"question"}]}]}}}`} {
		effect := must(run.NewDispatcherEffect(must(run.ParsePayload([]byte(payload))), unrepeatable))
		conformancetest.CheckDispatcherRejection(t, dispatcher, effect)
	}
}

func TestDispatcherRejectsToolContinuationFromAnotherProcess(t *testing.T) {
	tools := toolSetTest(t, scriptTool{name: "bound", invoke: func(context.Context, tool.Invocation) (tool.Result, error) {
		t.Error("foreign continuation executed a tool")
		return tool.Result{}, errors.New("must not run")
	}})
	config := Config{
		Name:        "test.continuation",
		Description: "Reject a continuation belonging to a foreign process.",
		Tools:       tools,
		Model: CallModel(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
			return nil, errors.New("unexpected model call")
		})),
	}
	bound := must(newDispatcher(must(newDefinition(config)), config))
	question := must(newInputRequest([]byte(`"Approve?"`), []byte(`{"type":"boolean"}`), []byte(`null`)))
	call := toolDispatch{
		Call:   requested("bound", "call"),
		Resume: &toolResume{Reference: testTurn(1).EffectID(0), InputRequest: question, InputResponse: []byte(`true`)},
	}
	conformancetest.CheckDispatcherRejection(t, bound, must(call.effect(tools.manifest())))
}
