package a2a_test

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/Tangerg/scope/a2a"
	"github.com/Tangerg/scope/core/tool"
)

var wireBindings = []string{"JSONRPC", "HTTP+JSON"}

const (
	wireQuestion  = "question 9007199254740993"
	wireArguments = `{"message":"question 9007199254740993"}`
	wireArtifact  = "published 9007199254740993"
)

func TestWireResultIsProjectedAsText(t *testing.T) {
	tests := []struct {
		name   string
		result string
		want   string
	}{
		{
			name:   "message",
			result: `{"message":{"messageId":"reply","role":"ROLE_AGENT","parts":[{"text":"message 9007199254740993"}]}}`,
			want:   "message 9007199254740993",
		},
		{
			name:   "completed task",
			result: wireTask("TASK_STATE_COMPLETED"),
			want:   wireArtifact,
		},
		{
			name:   "empty artifact",
			result: `{"task":{"id":"remote-task","contextId":"remote-context","status":{"state":"TASK_STATE_COMPLETED","message":{"messageId":"status","role":"ROLE_AGENT","parts":[{"text":"work completed"}]}},"artifacts":[{"artifactId":"published","parts":[{"text":""}]}]}}`,
			want:   "",
		},
	}
	for _, binding := range wireBindings {
		for _, test := range tests {
			t.Run(binding+"/"+test.name, func(t *testing.T) {
				output, err := callWireAgent(t, binding, test.result)
				if text, ok := output.Text(); err != nil || !ok || text != test.want {
					t.Fatalf("Call(%s) = %+v, %v, want %q", wireArguments, output, err, test.want)
				}
			})
		}
	}
}

func TestWireResultWithoutUsableOutputIsRefused(t *testing.T) {
	tests := []struct {
		name   string
		result string
		want   error
	}{
		{
			name:   "message of the caller",
			result: `{"message":{"messageId":"input","role":"ROLE_USER","parts":[{"text":"my request"}]}}`,
			want:   a2a.ErrInvalidResult,
		},
		{
			name:   "question of the caller",
			result: `{"task":{"id":"remote-task","contextId":"remote-context","status":{"state":"TASK_STATE_INPUT_REQUIRED","message":{"messageId":"input","role":"ROLE_USER","parts":[{"text":"my request"}]}}}}`,
			want:   a2a.ErrInvalidResult,
		},
		{
			name:   "status of the caller",
			result: `{"task":{"id":"remote-task","contextId":"remote-context","status":{"state":"TASK_STATE_COMPLETED","message":{"messageId":"input","role":"ROLE_USER","parts":[{"text":"my request"}]}}}}`,
			want:   a2a.ErrInvalidResult,
		},
		{
			name:   "artifact without a representation",
			result: wireMixedTask("TASK_STATE_COMPLETED"),
			want:   a2a.ErrUnsupportedContent,
		},
	}
	for _, binding := range wireBindings {
		for _, test := range tests {
			t.Run(binding+"/"+test.name, func(t *testing.T) {
				output, err := callWireAgent(t, binding, test.result)
				if !errors.Is(err, test.want) || len(output.Content) != 0 {
					t.Fatalf("Call(%s) = %+v, %v, want no output and %v", wireArguments, output, err, test.want)
				}
			})
		}
	}
}

func TestWireFailedTaskKeepsItsEvidence(t *testing.T) {
	for _, binding := range wireBindings {
		for _, state := range []string{"TASK_STATE_FAILED", "TASK_STATE_CANCELED", "TASK_STATE_REJECTED"} {
			t.Run(binding+"/"+state, func(t *testing.T) {
				_, err := callWireAgent(t, binding, wireTask(state))
				_, evidence := wireFailure(t, err)
				if !strings.Contains(evidence, wireArtifact) || !strings.Contains(evidence, "status detail") {
					t.Fatalf("failure lost evidence: %s", evidence)
				}
			})
		}
		t.Run(binding+"/artifact without a representation", func(t *testing.T) {
			_, err := callWireAgent(t, binding, wireMixedTask("TASK_STATE_FAILED"))
			failure, evidence := wireFailure(t, err)
			if !errors.Is(failure.Cause(), a2a.ErrUnsupportedContent) {
				t.Fatalf("mixed failure lost its cause: %v", err)
			}
			if !strings.Contains(evidence, "first|last") || strings.Contains(evidence, "incomplete-fragment") || !strings.Contains(evidence, "cannot represent") {
				t.Fatalf("mixed failure lost complete artifacts: %q", evidence)
			}
		})
	}
}

func TestWireUnfinishedTaskIsNotADefiniteFailure(t *testing.T) {
	for _, binding := range wireBindings {
		for _, state := range []string{"TASK_STATE_AUTH_REQUIRED", "TASK_STATE_WORKING"} {
			t.Run(binding+"/"+state, func(t *testing.T) {
				output, err := callWireAgent(t, binding, wireTask(state))
				if _, ok := errors.AsType[*tool.Failure](err); ok {
					t.Fatalf("unfinished task became a definite failure: %v", err)
				}
				remote, ok := errors.AsType[*a2a.RemoteAgentError](err)
				if !ok || remote.State != sdka2a.TaskState(state) || len(output.Content) != 0 {
					t.Fatalf("unfinished task = %+v, %v", output, err)
				}
			})
		}
	}
}

func TestWireAnswerContinuesOnlyTheTaskThatAsked(t *testing.T) {
	for _, binding := range wireBindings {
		t.Run(binding, func(t *testing.T) {
			var answerIDs []string
			remote := openWireAgent(t, binding, func(message wireMessage) string {
				if message.TaskID == "" {
					message.checkText(t, wireQuestion)
					return wireTask("TASK_STATE_INPUT_REQUIRED")
				}
				message.checkText(t, "Paris")
				if message.TaskID != "remote-task" || message.ContextID != "remote-context" {
					t.Errorf("wrong task continuation: %+v", message)
				}
				answerIDs = append(answerIDs, message.ID)
				return wireTask("TASK_STATE_COMPLETED")
			})
			bound, err := tool.Bind(remote)
			if err != nil {
				t.Fatal(err)
			}
			request := tool.Request{Name: bound.Contract().Definition().Name, Arguments: wireArguments}
			invocation, err := bound.Contract().Prepare(request, tool.Admission{})
			if err != nil {
				t.Fatal(err)
			}
			pending, err := bound.Call(t.Context(), invocation)
			if err != nil || pending.InputRequest == nil || string(pending.InputRequest.Prompt()) != `"status detail"` {
				t.Fatalf("unbound task question: %v %v", pending, err)
			}
			continuation, err := pending.InputRequest.Continuation(json.RawMessage(`"Paris"`))
			if err != nil {
				t.Fatal(err)
			}

			other := request
			other.Arguments = `{"message":"different"}`
			invocation, err = bound.Contract().Prepare(other, tool.Admission{Continuation: &continuation})
			if err != nil {
				t.Fatal(err)
			}
			if _, err = bound.Call(t.Context(), invocation); !errors.Is(err, a2a.ErrContinuationBinding) {
				t.Fatalf("cross-call answer: %v", err)
			}

			for range 2 {
				invocation, err = bound.Contract().Prepare(request, tool.Admission{Continuation: &continuation})
				if err != nil {
					t.Fatal(err)
				}
				complete, callErr := bound.Call(t.Context(), invocation)
				if text, _ := complete.Output.Text(); callErr != nil || complete.InputRequest != nil || text != wireArtifact {
					t.Fatalf("continuation = %+v, %v, want %q", complete, callErr, wireArtifact)
				}
			}
			if len(answerIDs) != 2 || answerIDs[0] == "" || answerIDs[1] != answerIDs[0] {
				t.Fatalf("message IDs of the answer = %q, want the same ID for the retry", answerIDs)
			}
		})
	}
}

// callWireAgent asks the question of an agent that answers with this result.
func callWireAgent(t *testing.T, binding, result string) (tool.Output, error) {
	t.Helper()
	remote := openWireAgent(t, binding, func(message wireMessage) string {
		message.checkText(t, wireQuestion)
		if message.TaskID != "" {
			t.Errorf("a new question continues task %q", message.TaskID)
		}
		return result
	})
	return invokeTestTool(t.Context(), remote, wireArguments)
}

// openWireAgent serves an agent whose JSON is written by hand, because the SDK
// that decodes it must not have encoded it as well. reply returns the result of
// a sent message.
func openWireAgent(t *testing.T, binding string, reply func(wireMessage) string) tool.Tool {
	t.Helper()
	var endpoint string
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		if request.Method == http.MethodGet {
			_, _ = fmt.Fprintf(writer, `{"name":"Wire Agent","supportedInterfaces":[{"url":%q,"protocolBinding":%q,"protocolVersion":"1.0"}],"defaultInputModes":["text/plain"],"defaultOutputModes":["text/plain"]}`, endpoint, binding)
			return
		}
		type sendMessage struct {
			Message wireMessage `json:"message"`
		}
		if binding != "JSONRPC" {
			var params sendMessage
			if err := jsonv2.UnmarshalRead(request.Body, &params); err != nil {
				t.Error(err)
				return
			}
			_, _ = fmt.Fprint(writer, reply(params.Message))
			return
		}
		var envelope struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params sendMessage     `json:"params"`
		}
		if err := jsonv2.UnmarshalRead(request.Body, &envelope); err != nil {
			t.Error(err)
			return
		}
		if envelope.Method != "SendMessage" {
			t.Errorf("method = %s", envelope.Method)
		}
		_, _ = fmt.Fprintf(writer, `{"jsonrpc":"2.0","id":%s,"result":%s}`, envelope.ID, reply(envelope.Params.Message))
	}))
	t.Cleanup(server.Close)
	endpoint = server.URL + "/rpc"
	tools, err := a2a.OpenToolSet(t.Context(), a2a.Endpoint{CardURL: server.URL, HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := tools.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	return tools.Tools()[0]
}

type wireMessage struct {
	ID        string `json:"messageId"`
	TaskID    string `json:"taskId"`
	ContextID string `json:"contextId"`
	Role      string `json:"role"`
	Parts     []struct {
		Text string `json:"text"`
	} `json:"parts"`
}

func (w wireMessage) checkText(t *testing.T, want string) {
	t.Helper()
	if w.Role != "ROLE_USER" || len(w.Parts) != 1 || w.Parts[0].Text != want {
		t.Errorf("message = %+v, want the user text %q", w, want)
	}
}

// wireTask is the result of a task that has published an artifact.
func wireTask(state string) string {
	return fmt.Sprintf(`{"task":{"id":"remote-task","contextId":"remote-context","status":{"state":%q,"message":{"messageId":"status","role":"ROLE_AGENT","parts":[{"text":"status detail"}]}},"artifacts":[{"artifactId":"published","parts":[{"text":"published 9007199254740993"}]}]}}`, state)
}

// wireMixedTask is the result of a task whose second artifact has no
// representation in a tool output.
func wireMixedTask(state string) string {
	return fmt.Sprintf(`{"task":{"id":"remote-task","contextId":"remote-context","status":{"state":%q},"artifacts":[{"artifactId":"a","parts":[{"text":"first|"}]},{"artifactId":"b","parts":[{"text":"incomplete-fragment"},{"text":"data","mediaType":"application/octet-stream"}]},{"artifactId":"c","parts":[{"text":"last"}]}]}}`, state)
}

func wireFailure(t *testing.T, err error) (*tool.Failure, string) {
	t.Helper()
	failure, ok := errors.AsType[*tool.Failure](err)
	if !ok || failure.Kind() != tool.FailureKindFailed {
		t.Fatalf("error = %v, want a definite task failure", err)
	}
	evidence, _ := failure.Output().Text()
	return failure, evidence
}
