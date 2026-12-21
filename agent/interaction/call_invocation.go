package interaction

import (
	"encoding/json/jsontext"
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// The reference alone denotes the original request. Progress replaces that
// obligation, never the reference used to resume the call. All positions are
// relative to the enclosing process.
type callInvocation struct {
	reference run.EffectPosition
	progress  callProgress
}

type callProgress interface{ callProgress() }

type resumedCall struct{ position run.EffectPosition }

// The proposal owns the child key, and the enclosing process is its parent.
type runningDelegate struct{}

func (resumedCall) callProgress()     {}
func (runningDelegate) callProgress() {}

const toolInputWaitPrefix = "tool.input."

type inputWait struct {
	Continuation run.EffectPosition `json:"continuation,omitzero"`
	Request      tool.InputRequest  `json:"request"`
}

func (*inputWait) callProgress() {}

func newInputWait(reference, settled run.EffectPosition, request tool.InputRequest) *inputWait {
	wait := &inputWait{Request: request}
	if settled != reference {
		wait.Continuation = settled
	}
	return wait
}

// A continuation that asks again must not accept a retry of an old answer.
func (i inputWait) key(reference run.EffectPosition) (run.WaitKey, error) {
	if i.Continuation.Valid() {
		reference = i.Continuation
	}
	return run.ParseWaitKey(toolInputWaitPrefix + strconv.FormatUint(reference.Step, 10) + "." + strconv.FormatUint(uint64(reference.Index), 10))
}

func (i inputWait) wait(reference run.EffectPosition) (run.Wait, error) {
	key, err := i.key(reference)
	if err != nil {
		return run.Wait{}, err
	}
	question, err := run.ParsePayload(i.Request.Prompt())
	if err != nil {
		return run.Wait{}, err
	}
	return run.Wait{Key: key, Question: question, AnswerSchema: i.Request.ResponseSchema(), MaxAnswerBytes: tool.MaxInputBytes}, nil
}

func (i *inputWait) resume(call chat.ToolCall, reference run.EffectID, signal run.Signal, tools toolManifest) (run.Effect, bool, error) {
	key, err := i.key(reference.Position())
	if err != nil || signal.Wait() != key {
		return run.Effect{}, false, err
	}
	effect, err := toolDispatchRequest{Call: call, Resume: &toolResume{Reference: reference, InputRequest: i.Request, InputResponse: signal.Payload().JSON()}}.effect(tools)
	return effect, err == nil, err
}

type callProgressWire struct {
	Reference    run.EffectPosition `json:"reference"`
	Continuation run.EffectPosition `json:"continuation,omitzero"`
	Input        *inputWait         `json:"input,omitzero"`
	Running      *runningDelegate   `json:"running,omitzero"`
	Result       *toolCallResult    `json:"result,omitzero"`
}

func (c callInvocation) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if c.progress == nil {
		return jsoncodec.Encode(encoder, &c.reference)
	}
	wire := callProgressWire{Reference: c.reference}
	switch value := c.progress.(type) {
	case resumedCall:
		wire.Continuation = value.position
	case *inputWait:
		wire.Input = value
	case runningDelegate:
		wire.Running = &value
	case *toolCallResult:
		wire.Result = value
	}
	return jsoncodec.Encode(encoder, &wire)
}

func (c *callInvocation) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	if decoder.PeekKind() == jsontext.KindString {
		var position run.EffectPosition
		if err := position.UnmarshalJSONFrom(decoder); err != nil {
			return err
		}
		*c = callInvocation{reference: position}
		return nil
	}
	wire, err := jsoncodec.Decode[callProgressWire](decoder)
	if err != nil {
		return err
	}
	if !wire.Reference.Valid() || !jsonwire.ExactlyOne(wire.Continuation.Valid(), wire.Input != nil, wire.Running != nil, wire.Result != nil) {
		return ErrInvalidExecutionState
	}
	var progress callProgress
	switch {
	case wire.Continuation.Valid():
		progress = resumedCall{position: wire.Continuation}
	case wire.Input != nil:
		progress = wire.Input
	case wire.Running != nil:
		progress = *wire.Running
	default:
		progress = wire.Result
	}
	*c = callInvocation{reference: wire.Reference, progress: progress}
	return nil
}

func (c *callInvocation) acceptDelegate(completion run.Completion, key run.ChildKey) error {
	start, err := child.AcceptStart(completion)
	if err != nil {
		return err
	}
	if rejection := start.Rejection(); rejection.Valid() {
		c.progress = new(rejectedDelegateStartResult(rejection))
		return nil
	}
	if actual, _ := start.Process().Key(); actual != key {
		return fmt.Errorf("%w: child start does not match the delegate", ErrInvalidProtocol)
	}
	c.progress = runningDelegate{}
	return nil
}

// A Host may resolve the Effect with any settlement. Admit the result against
// the bound program before advancing the call.
func (c *callInvocation) acceptToolSettlement(call chat.ToolCall, completion run.Completion, definition *definition) (*run.Failure, error) {
	envelope, failure, err := definition.decodeSettlement(operationToolCall, completion.Outcome)
	if err != nil {
		return nil, err
	}
	if failure.Valid() {
		return &failure, nil
	}
	outcome := envelope.ToolResult
	if outcome.InputRequest != nil {
		c.progress = newInputWait(c.reference, completion.Effect.Position(), *outcome.InputRequest)
		return nil, nil
	}
	if err = definition.validateCallResult(call.Name, *outcome.Completion, outcome.AdvertisementFailure); err != nil {
		return nil, err
	}
	c.progress = outcome.Completion
	if outcome.AdvertisementFailure == "" {
		return nil, nil
	}
	advertisement, err := run.NewFailure(FailureToolAdvertisementInvalid.Kind(), FailureToolAdvertisementInvalid.Code(), outcome.AdvertisementFailure)
	return &advertisement, err
}
