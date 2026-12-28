package a2a

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"iter"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"
	"github.com/a2aproject/a2a-go/v2/a2asrv"
	"github.com/a2aproject/a2a-go/v2/a2asrv/taskstore"

	"github.com/Tangerg/scope/core/tool"
)

func TestMalformedWaitExtensionNeverFallsBackToUnaddressedText(t *testing.T) {
	r := remoteTool{}
	const schema = `{"type":"string"}`
	fields := func(w, s any) map[string]any { return map[string]any{WaitMetadataKey: w, AnswerSchemaMetadataKey: s} }
	for _, tc := range []struct {
		name  string
		meta  map[string]any
		part  *sdka2a.Part
		cause error
	}{
		{"schema without address", map[string]any{AnswerSchemaMetadataKey: schema}, sdka2a.NewTextPart("question"), ErrInvalidResult},
		{"address without schema", map[string]any{WaitMetadataKey: "w"}, sdka2a.NewTextPart("question"), ErrInvalidResult},
		{"address is not text", fields(map[string]any{"process": "root", "key": "price"}, schema), sdka2a.NewTextPart("question"), ErrInvalidResult},
		{"blank address", fields(" ", schema), sdka2a.NewTextPart("question"), ErrInvalidResult},
		{"unencodable schema", fields("root/child/price", true), sdka2a.NewTextPart("question"), ErrInvalidResult},
		{"invalid schema", fields("root/child/price", "{"), sdka2a.NewTextPart("question"), nil},
		{"binary is not a question", fields("root/child/price", schema), sdka2a.NewRawPart([]byte{255}), ErrUnsupportedContent},
		{"incorrect MIME", fields("root/child/price", schema), &sdka2a.Part{Content: sdka2a.Text("html"), MediaType: "text/html"}, ErrUnsupportedContent},
		{"malformed MIME parameter", fields("root/child/price", schema), &sdka2a.Part{Content: sdka2a.Text("question"), MediaType: "text/plain; charset"}, ErrUnsupportedContent},
		{"malformed JSON question", fields("root/child/price", schema), &sdka2a.Part{Content: sdka2a.Text("{"), MediaType: "application/json"}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := sdka2a.NewMessage(sdka2a.MessageRoleAgent, tc.part)
			msg.Metadata = tc.meta
			task := &sdka2a.Task{ID: "remote-task", ContextID: "context", Status: sdka2a.TaskStatus{State: sdka2a.TaskStateInputRequired, Message: msg}}
			res, err := r.awaitInput(task, tool.Invocation{})
			if err == nil || res.InputRequest != nil || tc.cause != nil && !errors.Is(err, tc.cause) {
				t.Fatalf("input authority created from malformed remote evidence: %+v %v", res, err)
			}
		})
	}
}

func TestProtocolHandlerAndRemoteToolShareAnExactStructuredWait(t *testing.T) {
	const question = `{"ask":"exact amount","minimum":9007199254740993}`
	const schema = `{"type":"object","required":["amount"],"properties":{"amount":{"type":"integer"}},"additionalProperties":false}`
	const answer = `{"amount":9007199254740993}`
	const opaqueWait = "a name only this agent reads"
	s := httptest.NewUnstartedServer(nil)
	addr := "http://" + s.Listener.Addr().String() + "/rpc"
	card := &sdka2a.AgentCard{Name: "priced", Description: "Choose an exact amount", SupportedInterfaces: []*sdka2a.AgentInterface{sdka2a.NewAgentInterface(addr, sdka2a.TransportProtocolJSONRPC)}}
	var calls atomic.Int32
	var orig sdka2a.TaskInfo
	exec := a2asrv.AgentExecutorFunc(func(ctx context.Context, e *a2asrv.ExecutorContext) iter.Seq2[sdka2a.Event, error] {
		return func(yield func(sdka2a.Event, error) bool) {
			calls.Add(1)
			if e.StoredTask == nil {
				orig = e.TaskInfo()
				if !yield(sdka2a.NewSubmittedTask(e, e.Message), nil) {
					return
				}
				p := sdka2a.NewTextPart(question)
				p.MediaType = "Application/JSON; charset=utf-8"
				m := sdka2a.NewMessageForTask(sdka2a.MessageRoleAgent, e, p)
				m.Metadata = map[string]any{WaitMetadataKey: opaqueWait, AnswerSchemaMetadataKey: schema}
				yield(sdka2a.NewStatusUpdateEvent(e, sdka2a.TaskStateInputRequired, m), nil)
				return
			}
			m := e.Message
			if e.TaskInfo() != orig || m.ID == "" || m.TaskID != orig.TaskID || m.ContextID != orig.ContextID || m.Metadata[WaitMetadataKey] != opaqueWait || len(m.Parts) != 1 || m.Parts[0].MediaType != "application/json" || m.Parts[0].Text() != answer {
				t.Errorf("misbound or lossy reply: %+v", m)
			}
			if !yield(sdka2a.NewArtifactEvent(e, sdka2a.NewTextPart("accepted")), nil) {
				return
			}
			yield(sdka2a.NewStatusUpdateEvent(e, sdka2a.TaskStateCompleted, nil), nil)
		}
	})
	store := taskstore.NewInMemory(&taskstore.InMemoryStoreConfig{Authenticator: a2asrv.NewTaskStoreAuthenticator()})
	raw := a2asrv.NewHandler(exec, a2asrv.WithTaskStore(store))
	service, err := NewProtocolHTTPHandler(ProtocolServerConfig{Card: card, Handler: raw})
	if err != nil {
		t.Fatal(err)
	}
	s.Config.Handler = service
	s.Start()
	t.Cleanup(s.Close)
	card.SupportedInterfaces[0].URL = "https://changed.invalid/replaced"
	set, err := OpenToolSet(t.Context(), Endpoint{CardURL: s.URL, HTTPClient: s.Client()})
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
	req := tool.Request{Name: bound.Contract().Definition().Name, Arguments: `{"message":"quote"}`}
	inv, err := bound.Contract().Prepare(req, tool.Admission{})
	if err != nil {
		t.Fatal(err)
	}
	first, err := bound.Call(t.Context(), inv)
	if err != nil || first.InputRequest == nil {
		t.Fatal(first, err)
	}
	wait := first.InputRequest
	if string(wait.Prompt()) != question || calls.Load() != 1 {
		t.Fatalf("lost question or dispatched twice: %s, %d", wait.Prompt(), calls.Load())
	}
	if _, err = wait.Continuation(json.RawMessage(`{"amount":"wrong"}`)); err == nil {
		t.Fatal("invalid JSON answer passed schema admission")
	}
	var modified map[string]json.RawMessage
	if err = jsonv2.Unmarshal(wait.State(), &modified); err != nil {
		t.Fatal(err)
	}
	modified["unknown"] = json.RawMessage("true")
	state, err := jsonv2.Marshal(modified)
	if err != nil {
		t.Fatal(err)
	}
	future, err := tool.NewInputRequest(tool.InputRequestConfig{Prompt: wait.Prompt(), ResponseSchema: wait.ResponseSchema(), ContinuationState: state})
	if err != nil {
		t.Fatal(err)
	}
	bad, err := future.Continuation(json.RawMessage(answer))
	if err != nil {
		t.Fatal(err)
	}
	next, err := bound.Contract().Prepare(req, tool.Admission{Continuation: &bad})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = bound.Call(t.Context(), next); !errors.Is(err, ErrContinuationBinding) || calls.Load() != 1 {
		t.Fatal("unsupported state dispatched a request", err, calls.Load())
	}
	c, err := wait.Continuation(json.RawMessage(answer))
	if err != nil {
		t.Fatal(err)
	}
	next, err = bound.Contract().Prepare(req, tool.Admission{Continuation: &c})
	if err != nil {
		t.Fatal(err)
	}
	final, err := bound.Call(t.Context(), next)
	if err != nil {
		t.Fatal(err)
	}
	if text, ok := final.Output.Text(); !ok || text != "accepted" || calls.Load() != 2 {
		t.Fatalf("terminal state: %q calls=%d", text, calls.Load())
	}
}
