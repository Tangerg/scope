package managed_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Tangerg/go-sdk/jsonrpc"
	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/agent/workflow"
	"github.com/Tangerg/scope/core/modeltest"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/mcp"
	"github.com/Tangerg/scope/mcp/managed"
)

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

type request struct {
	Order string `json:"order"`
}

type decision struct {
	City string `json:"city"`
}

type definition struct {
	descriptor run.Descriptor
	wait       run.Wait
	starts     *atomic.Int64
}

func (d definition) Descriptor() run.Descriptor { return d.descriptor }

func (d definition) Start(in run.Payload) (run.Execution, error) {
	d.starts.Add(1)
	return execution{wait: d.wait}, nil
}

func (d definition) Restore(_ context.Context, point run.RestorePoint) (run.Execution, error) {
	_, err := point.State.Decode[struct{}]("test.booking")
	return execution{wait: d.wait}, err
}

type execution struct{ wait run.Wait }

func (execution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState("test.booking", struct{}{})
}

func (e execution) Step(_ context.Context, turn run.Turn) (run.Transition, error) {
	if turn.Step == 1 {
		return run.Yield(nil, e.wait)
	}
	if len(turn.Inbox.Messages()) != 1 {
		return run.Transition{}, run.ErrInvalidExecutionState
	}
	answer, ok := turn.Inbox.Messages()[0].(run.Signal)
	if !ok || answer.Wait() != e.wait.Key {
		return run.Transition{}, run.ErrInvalidMessage
	}
	return run.Complete(answer.Payload())
}

func program(build run.Build, starts *atomic.Int64) run.Program[request, decision] {
	input := must(jsonschema.For[request]())
	answer := must(jsonschema.Parse([]byte(`{"type":"object","properties":{"city":{"type":"string"}},"required":["city"],"additionalProperties":false}`)))
	d := definition{descriptor: must(run.NewDescriptor(run.DescriptorConfig{Name: "test.form", Description: "Select a city.", InputSchema: input, OutputSchema: must(jsonschema.For[decision]())})), wait: run.Wait{Key: must(run.ParseWaitKey("city")), Question: must(run.EncodePayload("Which city?")), AnswerSchema: answer}, starts: starts}
	child := must(build.Bind[request, decision](run.BindingConfig{Definition: d, Revision: "city"}))
	stage := must(workflow.Call("ask", run.ChildBinding{Program: child.Erase()}))
	return must(workflow.Compile[request, decision](build, workflow.Config{Name: "test.booking", Description: "Confirm a booking.", Stages: []workflow.Stage{stage}}))
}

type service struct {
	runtime *run.Runtime
	store   *run.MemoryStore
	server  *sdkmcp.Server
	grants  sync.Map
	starts  atomic.Int64
	cfg     managed.Config[request, decision]
}

func newService(t *testing.T) *service {
	t.Helper()
	storage := run.NewMemoryStore()
	rt := must(run.New(t.Context(), run.Config{Build: "managed-test", Store: storage}))
	s := &service{runtime: rt, store: storage, server: sdkmcp.NewServer(&sdkmcp.Implementation{Name: "managed", Version: "v1"}, nil)}
	t.Cleanup(func() {
		if err := rt.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	s.cfg = managed.Config[request, decision]{Runtime: rt, Program: program(rt.Build(), &s.starts), ResumeKey: [32]byte{42}, TokenLifetime: time.Minute,
		Authorize: func(_ context.Context, r *sdkmcp.CallToolRequest) (managed.Grant, error) {
			v, ok := s.grants.Load(r.Session)
			if !ok {
				return managed.Grant{}, errors.New("not authorized")
			}
			return v.(managed.Grant), nil
		},
		Project: func(d decision) (tool.Output, error) { return tool.NewTextOutput(d.City), nil }}
	if err := managed.Register(s.server, s.cfg); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestRegisterRejectsInvalidSDKAnnotationsBeforePublishing(t *testing.T) {
	s := newService(t)
	input := must(jsonschema.Parse([]byte(`{"type":"object","properties":{"order":{"type":"string","x-mcp-header":"bad header"}},"required":["order"]}`)))
	d := definition{descriptor: must(run.NewDescriptor(run.DescriptorConfig{Name: "test.invalid", Description: "Invalid transport annotation.", InputSchema: input, OutputSchema: must(jsonschema.For[decision]())})), starts: &s.starts}
	cfg := managed.Config[run.Payload, decision]{
		Runtime:   s.runtime,
		Program:   must(s.runtime.Build().Bind[run.Payload, decision](run.BindingConfig{Definition: d, Revision: "invalid-header"})),
		Authorize: s.cfg.Authorize, Project: s.cfg.Project,
		ResumeKey: s.cfg.ResumeKey, TokenLifetime: s.cfg.TokenLifetime,
	}
	if err := managed.Register(s.server, cfg); err == nil {
		t.Fatal("an invalid SDK descriptor was published")
	}
	client := s.connect(t, "session", true)
	listed, err := client.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed.Tools) != 1 || listed.Tools[0].Name != s.cfg.Program.Descriptor().Name() || s.starts.Load() != 0 {
		t.Fatalf("rejected admission changed the catalog or started work: %+v", listed.Tools)
	}
}

type identifiedTransport struct {
	sdkmcp.Transport
	id string
}

func (i identifiedTransport) Connect(ctx context.Context) (sdkmcp.Connection, error) {
	conn, err := i.Transport.Connect(ctx)
	if err != nil {
		return nil, err
	}
	return identifiedConnection{Connection: conn, id: i.id}, nil
}

type identifiedConnection struct {
	sdkmcp.Connection
	id string
}

func (i identifiedConnection) SessionID() string { return i.id }

func (s *service) connect(t *testing.T, session string, forms bool, nativeID ...string) *sdkmcp.ClientSession {
	t.Helper()
	st, ct := sdkmcp.NewInMemoryTransports()
	var transport sdkmcp.Transport = st
	if len(nativeID) == 1 {
		transport = identifiedTransport{Transport: st, id: nativeID[0]}
	}
	ss := must(s.server.Connect(t.Context(), transport, nil))
	t.Cleanup(func() { _ = ss.Close() })
	if session != "" {
		s.grants.Store(ss, managed.Grant{StartID: run.StartID{Scope: "tenant:1", Key: "order:1"}, Session: session})
	}
	caps := &sdkmcp.ClientCapabilities{}
	if forms {
		caps.Elicitation = &sdkmcp.ElicitationCapabilities{Form: &sdkmcp.FormElicitationCapabilities{}}
	}
	cl := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "host", Version: "v1"}, &sdkmcp.ClientOptions{Capabilities: caps, MultiRoundTrip: &sdkmcp.MultiRoundTripOptions{Disabled: true}})
	cs := must(cl.Connect(t.Context(), ct, nil))
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func call(ctx context.Context, s *sdkmcp.ClientSession, token string, replies sdkmcp.InputResponseMap, order string) (*sdkmcp.CallToolResult, error) {
	return s.CallTool(ctx, &sdkmcp.CallToolParams{Name: "test.booking", Arguments: request{Order: order}, RequestState: token, InputResponses: replies})
}

func answer(action string, fields map[string]any) sdkmcp.InputResponseMap {
	return sdkmcp.InputResponseMap{"answer": &sdkmcp.ElicitResult{Action: action, Content: fields}}
}

func wantCode(t *testing.T, err error, code int64) {
	t.Helper()
	if rpc, ok := errors.AsType[*jsonrpc.Error](err); !ok || rpc.Code != code {
		t.Fatalf("error = %T: %v, want JSON-RPC code %d", err, err, code)
	}
}

func TestManagedChildFormOverSDK(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	s := newService(t)
	first := s.connect(t, "session:one", true)
	other := s.connect(t, "session:two", true)
	denied := s.connect(t, "", true)
	incapable := s.connect(t, "session:one", false)
	_, err := call(ctx, denied, "", nil, "order")
	wantCode(t, err, managed.CodeUnauthorized)
	_, err = call(ctx, incapable, "", nil, "order")
	wantCode(t, err, managed.CodeUnsupportedForm)
	if s.starts.Load() != 0 {
		t.Fatal("authorization or capability rejection started work")
	}
	pending, err := call(ctx, first, "", nil, "order")
	if err != nil {
		t.Fatal(err)
	}
	form, ok := pending.InputRequests["answer"].(*sdkmcp.ElicitParams)
	if !ok || form.Message != "Which city?" || pending.RequestState == "" {
		t.Fatalf("pending: %#v", pending)
	}
	token := pending.RequestState
	accept := answer("accept", map[string]any{"city": "Paris"})
	for _, check := range []struct {
		cs           *sdkmcp.ClientSession
		token, order string
		reply        sdkmcp.InputResponseMap
		code         int64
	}{
		{other, token, "order", accept, managed.CodeInvalidContinuation}, {first, token + "x", "order", accept, managed.CodeInvalidContinuation},
		{first, token, "different", accept, managed.CodeInvalidContinuation}, {first, "", "order", accept, managed.CodeInvalidContinuation},
		{first, token, "order", nil, jsonrpc.CodeInvalidParams}, {first, token, "order", answer("decline", nil), managed.CodeDeclined}, {first, token, "order", answer("cancel", nil), managed.CodeCanceled},
		{first, token, "order", answer("accept", map[string]any{}), jsonrpc.CodeInvalidParams},
		{first, token, "order", answer("accept", map[string]any{"city": "Paris", "extra": int64(9007199254740993)}), jsonrpc.CodeInvalidParams},
	} {
		_, callErr := call(ctx, check.cs, check.token, check.reply, check.order)
		wantCode(t, callErr, check.code)
	}
	for _, retry := range []bool{false, true} {
		result, callErr := call(ctx, first, token, accept, "order")
		if callErr != nil || result.IsError || result.NeedsInput() || len(result.Content) != 1 || result.Content[0].(*sdkmcp.TextContent).Text != "Paris" {
			t.Fatalf("retry %t: %#v %v", retry, result, callErr)
		}
	}
	_, err = call(ctx, first, token, answer("accept", map[string]any{"city": "Berlin"}), "order")
	wantCode(t, err, jsonrpc.CodeInvalidParams)
	result, err := call(ctx, first, "", nil, "order")
	if err != nil || result.Content[0].(*sdkmcp.TextContent).Text != "Paris" || s.starts.Load() != 1 {
		t.Fatalf("resubmit: %#v %v starts=%d", result, err, s.starts.Load())
	}
}

func TestAManagedCallWithoutAResultTellsOnlyTheHostWhy(t *testing.T) {
	private := errors.New("private-managed-defect")
	for _, tc := range []struct {
		name   string
		defect func(*managed.Config[request, decision])
		code   int64
	}{
		{"refused start", func(c *managed.Config[request, decision]) {
			c.Authorize = func(context.Context, *sdkmcp.CallToolRequest) (managed.Grant, error) { return managed.Grant{}, private }
		}, managed.CodeUnauthorized},
		{"authorization panic", func(c *managed.Config[request, decision]) {
			c.Authorize = func(context.Context, *sdkmcp.CallToolRequest) (managed.Grant, error) { panic(private) }
		}, jsonrpc.CodeInternalError},
		{"unprojectable output", func(c *managed.Config[request, decision]) {
			c.Project = func(decision) (tool.Output, error) { return tool.Output{}, private }
		}, jsonrpc.CodeInternalError},
		{"projection panic", func(c *managed.Config[request, decision]) {
			c.Project = func(decision) (tool.Output, error) { panic(private) }
		}, jsonrpc.CodeInternalError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newService(t)
			tc.defect(&s.cfg)
			s.server = sdkmcp.NewServer(&sdkmcp.Implementation{Name: "defective", Version: "v1"}, nil)
			observed := make(chan error, 2)
			s.server.AddReceivingMiddleware(func(next sdkmcp.MethodHandler) sdkmcp.MethodHandler {
				return func(ctx context.Context, method string, request sdkmcp.Request) (sdkmcp.Result, error) {
					result, err := next(ctx, method, request)
					if method == "tools/call" && err != nil {
						observed <- err
					}
					return result, err
				}
			})
			if err := managed.Register(s.server, s.cfg); err != nil {
				t.Fatal(err)
			}
			client := s.connect(t, "session", true)
			pending, err := call(t.Context(), client, "", nil, "order")
			if err == nil {
				_, err = call(t.Context(), client, pending.RequestState, answer("accept", map[string]any{"city": "Paris"}), "order")
			}
			wantCode(t, err, tc.code)
			if strings.Contains(err.Error(), private.Error()) {
				t.Fatalf("the client reads the Host's defect: %v", err)
			}
			if cause := <-observed; !errors.Is(cause, private) {
				t.Fatalf("the Host cannot read the cause: %v", cause)
			}
		})
	}
}

func TestReadOnlyNodeDoesNotAcquireManagedChild(t *testing.T) {
	s := newService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	origin := s.connect(t, "shared-host-session", true)
	node := &service{server: sdkmcp.NewServer(&sdkmcp.Implementation{Name: "reader", Version: "v1"}, nil), runtime: must(run.New(ctx, run.Config{Build: "managed-test", Store: s.store})), cfg: s.cfg}
	t.Cleanup(func() {
		if err := node.runtime.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	node.cfg.Runtime = node.runtime
	node.cfg.Authorize = func(_ context.Context, r *sdkmcp.CallToolRequest) (managed.Grant, error) {
		v, ok := node.grants.Load(r.Session)
		if !ok {
			return managed.Grant{}, errors.New("denied")
		}
		return v.(managed.Grant), nil
	}
	if err := managed.Register(node.server, node.cfg); err != nil {
		t.Fatal(err)
	}
	reader := node.connect(t, "shared-host-session", true)
	original, err := call(ctx, origin, "", nil, "order")
	if err != nil {
		t.Fatal(err)
	}
	reply := answer("accept", map[string]any{"city": "Paris"})
	_, err = call(ctx, reader, original.RequestState, reply, "order")
	wantCode(t, err, managed.CodeUnavailable)
	echo, err := call(ctx, reader, "", nil, "order")
	if err != nil || !echo.NeedsInput() {
		t.Fatalf("read-only pending: %v %v", echo, err)
	}
	success, err := call(ctx, origin, echo.RequestState, reply, "order")
	if err != nil || success.Content[0].(*sdkmcp.TextContent).Text != "Paris" {
		t.Fatalf("owner acceptance: %v %v", success, err)
	}
	for _, initial := range []bool{false, true} {
		token := original.RequestState
		replies := reply
		if initial {
			token = ""
			replies = nil
		}
		got, callErr := call(ctx, reader, token, replies, "order")
		if callErr != nil || got.Content[0].(*sdkmcp.TextContent).Text != "Paris" {
			t.Fatalf("read-only terminal: %v %v", got, callErr)
		}
	}
	_, err = call(ctx, reader, original.RequestState, answer("accept", map[string]any{"city": "Rome"}), "order")
	wantCode(t, err, jsonrpc.CodeInvalidParams)
	head, err := s.runtime.Inspect(ctx, (run.StartID{Scope: "tenant:1", Key: "order:1"}).Root())
	if err != nil {
		t.Fatal(err)
	}
	if head.Epoch != 1 || s.starts.Load() != 1 {
		t.Fatal("read-only reconciliation acquired or repeated work")
	}
}

func TestScopeClientConsumesManagedServerForm(t *testing.T) {
	s := newService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cs := s.connect(t, "dialog", true)
	tools, err := modeltest.Collect(mcp.DiscoverTools(ctx, []mcp.ToolSource{{Session: cs}}, mcp.ToolDiscoveryConfig{}))
	if err != nil || len(tools) != 1 {
		t.Fatalf("discovery: %v %v", tools, err)
	}
	binding := must(tool.Bind(tools[0]))
	request := tool.Request{Name: binding.Contract().Definition().Name, Arguments: `{"order":"order"}`}
	first := must(binding.Call(ctx, must(binding.Contract().Prepare(request, tool.Admission{}))))
	if first.InputRequest == nil {
		t.Fatal("remote form was not a pending tool result")
	}
	response := must(first.InputRequest.Continuation(json.RawMessage(`{"action":"accept","content":{"city":"Paris"}}`)))
	done := must(binding.Call(ctx, must(binding.Contract().Prepare(request, tool.Admission{Continuation: &response}))))
	if got, _ := done.Output.Text(); got != "Paris" || s.starts.Load() != 1 {
		t.Fatalf("text=%s starts=%d", got, s.starts.Load())
	}
}

func TestNativeSessionsRemainIndependentOfHostDialog(t *testing.T) {
	s := newService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a := s.connect(t, "same-authorized-dialog", true, "native-a")
	b := s.connect(t, "same-authorized-dialog", true, "native-b")
	pending, err := call(ctx, a, "", nil, "order")
	if err != nil {
		t.Fatal(err)
	}
	reply := answer("accept", map[string]any{"city": "Paris"})
	_, err = call(ctx, b, pending.RequestState, reply, "order")
	wantCode(t, err, managed.CodeInvalidContinuation)
	result, err := call(ctx, a, pending.RequestState, reply, "order")
	if err != nil || result.Content[0].(*sdkmcp.TextContent).Text != "Paris" {
		t.Fatalf("native owner: %v %v", result, err)
	}
}

func TestOldMCPWriterDoesNotRepublishReplacedWait(t *testing.T) {
	s := newService(t)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	client := s.connect(t, "authenticated-dialog", true)
	pending, err := call(ctx, client, "", nil, "order")
	if err != nil || !pending.NeedsInput() {
		t.Fatalf("wait=%+v %v", pending, err)
	}
	id := run.StartID{Scope: "tenant:1", Key: "order:1"}
	before, err := s.runtime.Inspect(ctx, id.Root())
	if err != nil {
		t.Fatal(err)
	}
	owner, wait := pendingOwner(t, before)
	t.Cleanup(func() {
		clean, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		old := s.runtime.Process(before.Root)
		_ = old.Cancel(clean, run.Cancellation{Target: old.ID(), Reason: "finish superseded activation"})
		_, _ = old.Await(clean)
	})
	next := must(run.New(ctx, run.Config{Build: "managed-test", Store: s.store}))
	t.Cleanup(func() { _ = next.Close(context.Background()) })
	fresh, err := next.Recover(ctx, s.cfg.Program, before.Root)
	if err != nil {
		t.Fatal(err)
	}
	if err = next.Process(owner).Answer(ctx, wait.Key.ID(owner), map[string]string{"city": "Paris"}); err != nil {
		t.Fatal(err)
	}
	if _, err = fresh.Await(ctx); err != nil {
		t.Fatal(err)
	}
	result, err := call(ctx, client, "", nil, "order")
	if err != nil || result.NeedsInput() || len(result.Content) != 1 || result.Content[0].(*sdkmcp.TextContent).Text != "Paris" {
		t.Fatalf("superseded writer predicted another wait after durable completion: %+v %v", result, err)
	}
	retry, err := call(ctx, client, pending.RequestState, answer("accept", map[string]any{"city": "Paris"}), "order")
	if err != nil || retry.NeedsInput() || len(retry.Content) != 1 || retry.Content[0].(*sdkmcp.TextContent).Text != "Paris" {
		t.Fatalf("accepted answer replay reached stale writer: %+v %v", retry, err)
	}
}

func pendingOwner(t *testing.T, view run.TreeInspection) (run.ProcessID, run.Wait) {
	t.Helper()
	var owner run.ProcessID
	var wait run.Wait
	count := 0
	for _, process := range view.Processes {
		for _, pending := range process.Waits {
			owner, wait = process.ID, pending
			count++
		}
	}
	if count != 1 {
		t.Fatalf("pending waits = %d, want 1", count)
	}
	return owner, wait
}

func TestRegisterRejectsAnIncompleteConfiguration(t *testing.T) {
	s := newService(t)
	incomplete := s.cfg
	incomplete.TokenLifetime = 0
	for _, cfg := range []managed.Config[request, decision]{{}, incomplete} {
		if err := managed.Register(s.server, cfg); !errors.Is(err, managed.ErrInvalidConfig) {
			t.Fatalf("incomplete configuration = %v", err)
		}
	}
}

func TestManagedFormRoundTripPreservesEmptyAndExactNumbers(t *testing.T) {
	for _, tc := range []struct{ name, schema, value, invalid string }{
		{"empty", `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"optional":{"type":"string"}},"additionalProperties":false}`, `{}`, `{"extra":true}`},
		{"numeric", `{"$schema":"https://json-schema.org/draft/2020-12/schema","type":"object","properties":{"i":{"type":"integer","minimum":9007199254740993,"maximum":9007199254740993},"d":{"type":"number"}},"required":["i","d"],"additionalProperties":false}`, `{"d":0.123456789012345678901,"i":9007199254740993}`, `{"d":1,"i":9007199254740992}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			rt := must(run.New(ctx, run.Config{Build: "exact-form", Store: run.NewMemoryStore()}))
			t.Cleanup(func() { _ = rt.Close(context.Background()) })
			s := &service{runtime: rt, server: sdkmcp.NewServer(&sdkmcp.Implementation{Name: "exact-form", Version: "1"}, nil)}
			id := run.StartID{Scope: "test", Key: tc.name}
			def := definition{
				starts: &s.starts,
				descriptor: must(run.NewDescriptor(run.DescriptorConfig{
					Name: "test.exact", Description: "Return the submitted form.",
					InputSchema: must(jsonschema.For[request]()), OutputSchema: must(jsonschema.For[json.RawMessage]()),
				})),
				wait: run.Wait{
					Key: must(run.ParseWaitKey("form")), Question: must(run.EncodePayload("Submit?")),
					AnswerSchema: must(jsonschema.Parse([]byte(tc.schema))),
				},
			}
			p := must(rt.Build().Bind[request, json.RawMessage](run.BindingConfig{Definition: def, Revision: "wire"}))
			err := managed.Register(s.server, managed.Config[request, json.RawMessage]{
				Runtime: rt, Program: p, ResumeKey: [32]byte{42}, TokenLifetime: time.Minute,
				Authorize: func(context.Context, *sdkmcp.CallToolRequest) (managed.Grant, error) {
					return managed.Grant{StartID: id, Session: "one"}, nil
				},
				Project: func(value json.RawMessage) (tool.Output, error) { return tool.NewTextOutput(string(value)), nil },
			})
			if err != nil {
				t.Fatal(err)
			}
			session := s.connect(t, "one", true)
			candidates := must(modeltest.Collect(mcp.DiscoverTools(ctx, []mcp.ToolSource{{Session: session}}, mcp.ToolDiscoveryConfig{})))
			if len(candidates) != 1 {
				t.Fatalf("tools = %d", len(candidates))
			}
			bound := must(tool.Bind(candidates[0]))
			call := tool.Request{Name: bound.Contract().Name(), Arguments: `{"order":"verify"}`}
			pending, err := bound.Call(ctx, must(bound.Contract().Prepare(call, tool.Admission{})))
			if err != nil || pending.InputRequest == nil {
				t.Fatalf("form missing: %+v, %v", pending, err)
			}
			if _, wrong := pending.InputRequest.Continuation(json.RawMessage(`{"action":"accept","content":` + tc.invalid + `}`)); wrong == nil {
				t.Fatal("invalid answer admitted")
			}
			reply := must(pending.InputRequest.Continuation(json.RawMessage(`{"action":"accept","content":` + tc.value + `}`)))
			result, err := bound.Call(ctx, must(bound.Contract().Prepare(call, tool.Admission{Continuation: &reply})))
			if err != nil {
				t.Fatal(err)
			}
			if text, ok := result.Output.Text(); !ok || text != tc.value {
				t.Fatalf("committed answer = %s, want %s", text, tc.value)
			}
		})
	}
}
