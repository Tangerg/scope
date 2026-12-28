package a2a_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/a2a"
	"github.com/Tangerg/scope/core/tool"
)

func TestContinuationSurvivesReconstructionOnlyWithinItsAuthority(t *testing.T) {
	agent := newContinuationAgent(t)
	request, continuation := agent.ask(t)
	for _, test := range []struct {
		name   string
		change func(*a2a.Endpoint)
		valid  bool
	}{
		{"different principal", func(e *a2a.Endpoint) { e.ContinuationIdentity = "principal-b/revision-1" }, false},
		{"different revision", func(e *a2a.Endpoint) { e.ContinuationIdentity = "principal-a/revision-2" }, false},
		{"different discovery", func(e *a2a.Endpoint) { e.CardURL += "/other" }, false},
		{"different tool", func(e *a2a.Endpoint) { e.Name = "other" }, false},
		{"different remote URL", func(*a2a.Endpoint) { agent.path.Store("/other-rpc") }, false},
		{"different remote tenant", func(*a2a.Endpoint) { agent.tenant.Store("another-tenant") }, false},
		{"ephemeral", func(e *a2a.Endpoint) { e.ContinuationIdentity = "" }, false},
		{"same authority", func(*a2a.Endpoint) {}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			agent.path.Store(continuationPath)
			agent.tenant.Store("")
			endpoint := agent.endpoint()
			test.change(&endpoint)
			calls, err := agent.answer(t, endpoint, request, continuation)
			if test.valid {
				if err != nil || calls != 1 {
					t.Fatalf("reconstruction did not resume: calls=%d err=%v", calls, err)
				}
			} else if !errors.Is(err, a2a.ErrContinuationBinding) || calls != 0 {
				t.Fatalf("foreign continuation dispatched: calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestContinuationAcceptsOnlyAReplyOfItsTask(t *testing.T) {
	agent := newContinuationAgent(t)
	request, continuation := agent.ask(t)
	for _, test := range []struct {
		name  string
		reply continuationReply
		want  error
	}{
		{"same task and context", continuationReply{"task", "context"}, nil},
		{"foreign task", continuationReply{"other", "context"}, a2a.ErrContinuationBinding},
		{"foreign context", continuationReply{"task", "other"}, a2a.ErrContinuationBinding},
		{"missing task", continuationReply{"", "context"}, a2a.ErrContinuationBinding},
		{"missing context", continuationReply{"task", ""}, a2a.ErrContinuationBinding},
	} {
		t.Run(test.name, func(t *testing.T) {
			agent.reply.Store(&test.reply)
			if calls, err := agent.answer(t, agent.endpoint(), request, continuation); calls != 1 || !errors.Is(err, test.want) {
				t.Fatalf("answer to %+v: calls=%d err=%v, want one call and %v", test.reply, calls, err, test.want)
			}
		})
	}
}

const continuationPath = "/rpc"

type continuationReply struct{ task, context string }

// continuationAgent asks for approval, and completes its task with the answer.
type continuationAgent struct {
	t      *testing.T
	server *httptest.Server
	calls  atomic.Int32

	// path and tenant are what the agent advertises.
	path   atomic.Value
	tenant atomic.Value
	// reply makes the agent accept the answer with a message instead of its task.
	reply atomic.Pointer[continuationReply]
}

func newContinuationAgent(t *testing.T) *continuationAgent {
	t.Helper()
	agent := &continuationAgent{t: t}
	agent.path.Store(continuationPath)
	agent.tenant.Store("")
	agent.server = httptest.NewServer(agent)
	t.Cleanup(agent.server.Close)
	return agent
}

func (c *continuationAgent) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if r.Method == http.MethodGet {
		_, _ = fmt.Fprintf(w, `{"name":"Stable Agent","supportedInterfaces":[{"url":%q,"tenant":%q,"protocolBinding":"JSONRPC","protocolVersion":"1.0"}],"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"]}`, c.server.URL+c.path.Load().(string), c.tenant.Load())
		return
	}
	c.calls.Add(1)
	var request struct {
		ID     json.RawMessage `json:"id"`
		Params struct {
			Message struct {
				ID        string `json:"messageId"`
				TaskID    string `json:"taskId"`
				ContextID string `json:"contextId"`
			} `json:"message"`
		} `json:"params"`
	}
	if err := jsonv2.UnmarshalRead(r.Body, &request); err != nil {
		c.t.Error(err)
		return
	}
	state := "TASK_STATE_INPUT_REQUIRED"
	if message := request.Params.Message; message.TaskID != "" {
		if message.TaskID != "task" || message.ContextID != "context" || message.ID == "" {
			c.t.Errorf("lost original task identity: %+v", message)
		}
		if reply := c.reply.Load(); reply != nil {
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"message":{"messageId":"reply","taskId":%q,"contextId":%q,"role":"ROLE_AGENT","parts":[{"text":"accepted"}]}}}`, request.ID, reply.task, reply.context)
			return
		}
		state = "TASK_STATE_COMPLETED"
	}
	_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"task":{"id":"task","contextId":"context","status":{"state":%q,"message":{"messageId":"question","role":"ROLE_AGENT","parts":[{"text":"Approve?"}]}}}}}`, request.ID, state)
}

func (c *continuationAgent) endpoint() a2a.Endpoint {
	return a2a.Endpoint{CardURL: c.server.URL, HTTPClient: c.server.Client(), ContinuationIdentity: "principal-a/revision-1"}
}

// ask calls the agent through a tool set that is closed again, and returns the
// continuation that a caller restores from the saved question.
func (c *continuationAgent) ask(t *testing.T) (tool.Request, tool.Continuation) {
	t.Helper()
	set, bound := openContinuationTool(t, c.endpoint())
	request := tool.Request{Name: bound.Contract().Name(), Arguments: `{"message":"start"}`}
	invocation, err := bound.Contract().Prepare(request, tool.Admission{})
	if err != nil {
		t.Fatal(err)
	}
	pending, err := bound.Call(t.Context(), invocation)
	if err != nil || pending.InputRequest == nil {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
	if closeErr := set.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	saved := pending.InputRequest
	restored, err := tool.NewInputRequest(tool.InputRequestConfig{Prompt: saved.Prompt(), ResponseSchema: saved.ResponseSchema(), ContinuationState: saved.State()})
	if err != nil {
		t.Fatal(err)
	}
	continuation, err := restored.Continuation(json.RawMessage(`"approved"`))
	if err != nil {
		t.Fatal(err)
	}
	return request, continuation
}

// answer continues request through a new tool set, and returns how often that
// called the agent.
func (c *continuationAgent) answer(t *testing.T, endpoint a2a.Endpoint, request tool.Request, continuation tool.Continuation) (int32, error) {
	t.Helper()
	_, bound := openContinuationTool(t, endpoint)
	request.Name = bound.Contract().Name()
	invocation, err := bound.Contract().Prepare(request, tool.Admission{Continuation: &continuation})
	if err != nil {
		t.Fatal(err)
	}
	before := c.calls.Load()
	_, err = bound.Call(t.Context(), invocation)
	return c.calls.Load() - before, err
}

func openContinuationTool(t *testing.T, endpoint a2a.Endpoint) (*a2a.ToolSet, tool.Binding) {
	t.Helper()
	set, err := a2a.OpenToolSet(t.Context(), endpoint)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := set.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	bound, err := tool.Bind(set.Tools()[0])
	if err != nil {
		t.Fatal(err)
	}
	return set, bound
}
