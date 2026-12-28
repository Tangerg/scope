package managed

import (
	"context"
	"crypto/sha256"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/Tangerg/go-sdk/jsonrpc"
	sdkmcp "github.com/Tangerg/go-sdk/mcp"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/mcp"
	"github.com/Tangerg/scope/mcp/internal/elicitation"
	"github.com/Tangerg/scope/mcp/internal/registration"
)

// Grant is what [Config.Authorize] allows a call to do.
//
// StartID identifies the run and must be the same when the client answers a
// question of the run. Session identifies the conversation, and it is required
// if the transport has no session ID.
type Grant struct {
	StartID run.StartID
	Session string
}

type Config[I, O any] struct {
	Runtime *run.Runtime
	Program run.Program[I, O]
	// Authorize authenticates the caller of every call. The ID, headers, and
	// metadata of a request do not prove who sent it.
	Authorize func(context.Context, *sdkmcp.CallToolRequest) (Grant, error)
	// Project converts the output of a run. It can be called more than once for
	// one run, so it must be deterministic and have no side effects.
	Project func(O) (tool.Output, error)
	// ResumeKey encrypts the tokens and must be the same in all replicas. A new
	// key invalidates all earlier tokens.
	ResumeKey     [resumeKeyBytes]byte
	TokenLifetime time.Duration
}

var ErrInvalidConfig = errors.New("mcp/managed: invalid configuration")

func (c Config[I, O]) Validate() error {
	if c.Runtime == nil || !c.Program.Valid() || c.Authorize == nil || c.Project == nil {
		return fmt.Errorf("%w: runtime, program, authorization and output projection are required", ErrInvalidConfig)
	}
	if c.ResumeKey == ([resumeKeyBytes]byte{}) || c.TokenLifetime <= 0 {
		return fmt.Errorf("%w: resume key and token lifetime are required", ErrInvalidConfig)
	}
	return nil
}

// Codes of the protocol errors of a call. After CodeDeclined and CodeCanceled
// the question is still open. After CodeStartUnknown the run may have started,
// so the next attempt needs the same [Grant.StartID].
const (
	CodeUnavailable         = -32051
	CodeDeclined            = -32052
	CodeCanceled            = -32053
	CodeUnauthorized        = -32054
	CodeInvalidContinuation = -32055
	CodeUnsupportedForm     = -32056
	CodeStartUnknown        = -32057
)

const terminatedRunNotice = "Managed run ended: "

func rpc(code int64, message string) *jsonrpc.Error {
	return &jsonrpc.Error{Code: code, Message: message}
}

var (
	errContinuation = rpc(CodeInvalidContinuation, "invalid, expired, or differently bound continuation")
	errPermission   = rpc(CodeUnauthorized, "managed call is not authorized")
	errUnavailable  = rpc(CodeUnavailable, "managed run is unavailable on this writer; reconcile the authorized start")
	errForm         = rpc(CodeUnsupportedForm, "this call requires MCP 2026-07-28 flat form elicitation")
	errArguments    = rpc(jsonrpc.CodeInvalidParams, "invalid managed tool arguments or answer")
	errStartUnknown = rpc(CodeStartUnknown, "initial acceptance is unconfirmed; retry only with the same authorized start identity")
)

type binding[I, O any] struct {
	cfg    Config[I, O]
	issuer issuer
}

// Register adds a program to server as a tool with the name, description, and
// input schema of its descriptor.
func Register[I, O any](server *sdkmcp.Server, config Config[I, O]) error {
	if server == nil {
		return mcp.ErrNilServer
	}
	if err := config.Validate(); err != nil {
		return err
	}
	d := config.Program.Descriptor()
	definition := tool.Definition{Name: d.Name(), Description: d.Description(), InputSchema: d.InputSchema()}
	if err := definition.Validate(); err != nil {
		return err
	}
	signer, err := newIssuer(config.ResumeKey, config.TokenLifetime)
	if err != nil {
		return err
	}
	b := &binding[I, O]{cfg: config, issuer: signer}
	return registration.Register(server, registration.NewTool(definition, b.call))
}

type admittedCall[I any] struct {
	start     run.StartID
	input     I
	authority []byte
}

func (b *binding[I, O]) call(ctx context.Context, req *sdkmcp.CallToolRequest) (*sdkmcp.CallToolResult, error) {
	call, err := b.admit(ctx, req)
	if err != nil {
		return nil, err
	}
	if req.Params.RequestState == "" {
		if req.Params.InputResponses != nil {
			return nil, errContinuation
		}
		return b.start(ctx, call)
	}
	return b.resume(ctx, call, req.Params)
}

func (b *binding[I, O]) admit(ctx context.Context, req *sdkmcp.CallToolRequest) (admittedCall[I], error) {
	if req == nil || req.Params == nil || req.Session == nil {
		return admittedCall[I]{}, errArguments
	}
	grant, err := b.cfg.Authorize(ctx, req)
	if err != nil {
		return admittedCall[I]{}, &registration.CallFailure{Public: errPermission, Cause: err}
	}
	if !grant.StartID.Valid() || grant.Session == "" && req.Session.ID() == "" {
		return admittedCall[I]{}, errPermission
	}
	caps := req.ClientCapabilities()
	if !elicitation.Supported(req.ProtocolVersion()) || caps == nil || caps.Elicitation == nil || caps.Elicitation.Form == nil && caps.Elicitation.URL != nil {
		return admittedCall[I]{}, errForm
	}
	payload, err := run.ParsePayload([]byte(tool.Request{Arguments: string(req.Params.Arguments)}.Input()))
	if err != nil {
		return admittedCall[I]{}, errArguments
	}
	payload, err = b.cfg.Program.Descriptor().AdmitInput(payload)
	if err != nil {
		return admittedCall[I]{}, errArguments
	}
	input, err := payload.Decode[I]()
	if err != nil {
		return admittedCall[I]{}, errArguments
	}
	authority, err := jsonv2.Marshal(callAuthority{
		Domain:  authorizationDomain,
		Program: b.cfg.Program.Ref().Digest().String(),
		Name:    b.cfg.Program.Descriptor().Name(),
		Native:  req.Session.ID(), Session: grant.Session, Start: grant.StartID,
		Arguments: sha256.Sum256(payload.JSON()),
	})
	if err != nil {
		return admittedCall[I]{}, registration.NoResult(err)
	}
	return admittedCall[I]{start: grant.StartID, input: input, authority: authority}, nil
}

func (b *binding[I, O]) start(ctx context.Context, call admittedCall[I]) (*sdkmcp.CallToolResult, error) {
	_, err := b.cfg.Runtime.Start(ctx, b.cfg.Program, run.StartRequest[I]{ID: call.start, Input: call.input})
	if err == nil {
		return b.observe(ctx, call.start, call.authority)
	}
	if _, ok := errors.AsType[*run.StartConflictError](err); ok {
		return nil, errArguments
	}
	return nil, &registration.CallFailure{Public: errStartUnknown, Cause: err}
}

func (b *binding[I, O]) resume(ctx context.Context, call admittedCall[I], params *sdkmcp.CallToolParamsRaw) (*sdkmcp.CallToolResult, error) {
	continuation, err := b.issuer.open(params.RequestState, call.authority)
	if err != nil {
		return nil, errContinuation
	}
	head, err := b.cfg.Runtime.Inspect(ctx, call.start.Root())
	if err != nil {
		return nil, unavailable(err)
	}
	wait, err := continuation.resolve(ctx, b.cfg.Runtime, head)
	if err != nil {
		return nil, err
	}
	reply, err := parseFormReply(params.InputResponses)
	if err != nil {
		return nil, err
	}
	if reply.action != elicitation.Accept {
		return nil, reply.rejection(pending(head, wait))
	}
	if err := b.cfg.Runtime.Process(head.Root).Answer(ctx, wait, reply.answer); err != nil {
		return nil, answerFailure(err)
	}
	return b.observe(ctx, call.start, call.authority)
}

func pending(head run.TreeInspection, wait run.WaitID) bool {
	process, _ := head.Process(wait.Process)
	return slices.ContainsFunc(process.Waits, func(open run.Wait) bool { return open.Key == wait.Key })
}

func unavailable(cause error) error {
	return &registration.CallFailure{Public: errUnavailable, Cause: cause}
}

func answerFailure(err error) error {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return err
	case errors.Is(err, run.ErrSignalConflict), errors.Is(err, run.ErrSignalRejected), errors.Is(err, run.ErrInvalidPayload):
		return errArguments
	case errors.Is(err, run.ErrWaitNotPending), errors.Is(err, run.ErrProcessFinished):
		return errContinuation
	default:
		return unavailable(err)
	}
}

func (b *binding[I, O]) observe(ctx context.Context, id run.StartID, auth []byte) (*sdkmcp.CallToolResult, error) {
	for head, err := range b.cfg.Runtime.Watch(ctx, id.Root()) {
		if err != nil {
			return nil, unavailable(err)
		}
		if out, err := b.outcome(head, auth); out != nil || err != nil {
			return out, err
		}
	}
	return nil, errUnavailable
}

func (b *binding[I, O]) outcome(head run.TreeInspection, auth []byte) (*sdkmcp.CallToolResult, error) {
	root, ok := head.Process(head.Root)
	if !ok || root.Program != b.cfg.Program.Ref() {
		return nil, errContinuation
	}
	if root.Termination.Valid() {
		v, ok := root.Termination.Output()
		if !ok {
			return &sdkmcp.CallToolResult{IsError: true, Content: []sdkmcp.Content{&sdkmcp.TextContent{Text: terminatedRunNotice + root.Termination.Status().String()}}}, nil
		}
		value, err := b.cfg.Program.Descriptor().DecodeOutput[O](v)
		if err != nil {
			return nil, registration.NoResult(err)
		}
		rendered, err := b.cfg.Project(value)
		if err != nil {
			return nil, registration.NoResult(err)
		}
		out, err := mcp.EncodeToolResult(rendered)
		if err != nil {
			return nil, registration.NoResult(err)
		}
		return out, nil
	}
	for _, process := range head.Processes {
		if len(process.Waits) == 0 {
			continue
		}
		wait := process.Waits[0]
		f, err := form(wait)
		if err != nil {
			return nil, err
		}
		token, err := b.issuer.seal(wait.Key.ID(process.ID), auth)
		if err != nil {
			return nil, registration.NoResult(err)
		}
		return &sdkmcp.CallToolResult{RequestState: token, InputRequests: sdkmcp.InputRequestMap{formInputKey: f}}, nil
	}
	return nil, nil
}
