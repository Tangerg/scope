package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"fmt"

	"github.com/Tangerg/scope/mcp/internal/elicitation"

	sdkmcp "github.com/Tangerg/go-sdk/mcp"
	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"
	"go.opentelemetry.io/otel/trace"

	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/otel/errortelemetry"
)

// RemoteTool is a tool of an MCP server. Identity returns the name of its
// source and its name on the server, which can differ from the name in its
// Definition.
type RemoteTool interface {
	toolcontract.Tool
	Identity() (sourceName, remoteName string)
}

type remoteTool struct {
	binding           string
	session           *sdkmcp.ClientSession
	descriptor        descriptorSnapshot
	requestMeta       RequestMetaFunc
	sourceName        string
	concurrencyPolicy ToolConcurrencyPolicy
}

var _ RemoteTool = remoteTool{}

func (r remoteTool) Definition() toolcontract.Definition { return r.descriptor.definition }

func (r remoteTool) Identity() (sourceName, remoteName string) {
	return r.sourceName, r.descriptor.remoteName
}

func (r remoteTool) ConcurrencyPolicy() func(toolcontract.Invocation) (string, bool) {
	if r.concurrencyPolicy == nil {
		return nil
	}
	policy, sourceName, remoteName := r.concurrencyPolicy, r.sourceName, r.descriptor.remoteName
	annotations := r.descriptor.toolAnnotations
	return func(invocation toolcontract.Invocation) (string, bool) {
		return policy(sourceName, remoteName, cloneToolAnnotations(annotations), invocation)
	}
}

func (r remoteTool) Call(ctx context.Context, invocation toolcontract.Invocation) (out toolcontract.Result, err error) {
	remoteName := r.descriptor.remoteName
	ctx, span := mcpTracer.Start(ctx, "mcp.tool.call "+remoteName,
		trace.WithSpanKind(trace.SpanKindClient),
		trace.WithAttributes(semconv.GenAIToolName(remoteName)),
	)
	defer errortelemetry.Finish(&err, func(observed error) {
		if observed != nil {
			errortelemetry.Record(span, errortelemetry.Classify(observed))
		}
		span.End()
	})

	params := &sdkmcp.CallToolParams{
		Name:      remoteName,
		Arguments: json.RawMessage(invocation.Arguments()),
	}
	if r.requestMeta != nil {
		native := r.requestMeta(ctx, invocation)
		if native != nil {
			params.Meta = make(sdkmcp.Meta, len(native))
			for name, value := range native {
				params.Meta[name] = bytes.Clone(value)
			}
		}
	}

	if continuation, ok := invocation.Continuation(); ok {
		if resumeErr := r.resume(params, invocation, continuation); resumeErr != nil {
			return toolcontract.Result{}, resumeErr
		}
	}
	traced, sent := httpguard.WithSendTrace(ctx)
	result, err := r.session.CallTool(traced, params)
	if sdkmcp.RequestNotSent(err) || err != nil && !sent() && ctx.Err() == nil {
		failure, failureErr := toolcontract.NewFailure(toolcontract.FailureConfig{
			Kind:   toolcontract.FailureKindFailed,
			Cause:  err,
			Output: toolcontract.NewTextOutput("The remote tool request could not be sent."),
		})
		if failureErr != nil {
			return toolcontract.Result{}, failureErr
		}
		return toolcontract.Result{}, failure
	}
	if err != nil {
		return toolcontract.Result{}, fmt.Errorf("mcp: call tool %q: %w", remoteName, err)
	}
	if result != nil && result.NeedsInput() {
		return r.input(invocation, result)
	}
	output, err := remoteResult{remoteName: remoteName, value: result}.unwrap()
	return toolcontract.Result{Output: output}, err
}

type remoteCheckpoint struct {
	Binding   string            `json:"binding"`
	Args      [sha256.Size]byte `json:"args"`
	RequestID string            `json:"request_id"`
	State     string            `json:"state"`
}

func (r remoteTool) input(invocation toolcontract.Invocation, result *sdkmcp.CallToolResult) (toolcontract.Result, error) {
	if initialized := r.session.InitializeResult(); initialized == nil || !elicitation.Supported(initialized.ProtocolVersion) || len(result.InputRequests) != 1 {
		return toolcontract.Result{}, ErrIncompleteResult
	}
	for id, req := range result.InputRequests {
		form, schema, err := admitElicitationForm(id, req)
		if err != nil {
			return toolcontract.Result{}, err
		}
		state, err := jsonv2.Marshal(remoteCheckpoint{Binding: r.binding, Args: sha256.Sum256([]byte(invocation.Arguments())), RequestID: id, State: result.RequestState})
		if err != nil {
			return toolcontract.Result{}, err
		}
		prompt, err := jsonv2.Marshal(form.Message)
		if err != nil {
			return toolcontract.Result{}, err
		}
		request, err := toolcontract.NewInputRequest(toolcontract.InputRequestConfig{Prompt: prompt, ResponseSchema: schema, ContinuationState: state})
		if err != nil {
			return toolcontract.Result{}, err
		}
		return toolcontract.Result{InputRequest: &request}, nil
	}
	return toolcontract.Result{}, ErrIncompleteResult
}

func admitElicitationForm(id string, request sdkmcp.InputRequest) (*sdkmcp.ElicitParams, jsonschema.Schema, error) {
	form, ok := request.(*sdkmcp.ElicitParams)
	if !ok || form == nil || id == "" || form.Message == "" || form.URL != "" || form.ElicitationID != "" || (form.Mode != "" && form.Mode != elicitation.FormMode) || form.RequestedSchema == nil {
		return nil, jsonschema.Schema{}, ErrIncompleteResult
	}
	content, ok := form.RequestedSchema.(map[string]any)
	if !ok {
		return nil, jsonschema.Schema{}, ErrIncompleteResult
	}
	schema, err := elicitationResponseSchema(content)
	if err != nil {
		return nil, jsonschema.Schema{}, err
	}
	return form, schema, nil
}

func (r remoteTool) resume(params *sdkmcp.CallToolParams, invocation toolcontract.Invocation, continuation toolcontract.Continuation) error {
	var checkpoint remoteCheckpoint
	if err := jsonv2.Unmarshal(continuation.State(), &checkpoint, jsonv2.RejectUnknownMembers(true)); err != nil {
		return fmt.Errorf("%w: malformed remote checkpoint", ErrContinuationBinding)
	}
	if checkpoint.Binding != r.binding || checkpoint.RequestID == "" || checkpoint.Args != sha256.Sum256([]byte(invocation.Arguments())) {
		return ErrContinuationBinding
	}
	var answer struct {
		Action  string               `json:"action"`
		Content sdkmcp.ElicitContent `json:"content"`
	}
	if err := jsonv2.Unmarshal(continuation.Response(), &answer, jsonv2.RejectUnknownMembers(true)); err != nil {
		return err
	}
	if !elicitation.ValidResponse(answer.Action, answer.Content != nil) {
		return ErrContinuationBinding
	}
	params.InputResponses = sdkmcp.InputResponseMap{checkpoint.RequestID: &sdkmcp.ElicitResult{Action: answer.Action, Content: answer.Content}}
	params.RequestState = checkpoint.State
	return nil
}
