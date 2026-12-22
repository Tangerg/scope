package interaction

import (
	"encoding/json/jsontext"
	"strconv"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

// The reference alone awaits the settlement of the original request. Progress
// replaces that obligation, never the reference used to resume the call. All
// positions are relative to the enclosing process.
type callInvocation struct {
	reference run.EffectPosition
	progress  callProgress
}

// awaited is the Effect whose settlement advances the call, or zero when none
// does: the call has its result or needs an answer first.
func (c *callInvocation) awaited() run.EffectPosition {
	if c.progress == nil {
		return c.reference
	}
	if resumed, ok := c.progress.(resumedCall); ok {
		return resumed.position
	}
	return run.EffectPosition{}
}

// continuation is the latest Effect that resumed the call, if any did.
func (c *callInvocation) continuation() run.EffectPosition {
	switch progress := c.progress.(type) {
	case resumedCall:
		return progress.position
	case *inputWait:
		return progress.Continuation
	default:
		return run.EffectPosition{}
	}
}

func (c *callInvocation) done() bool {
	_, done := c.progress.(*toolCallResult)
	return done
}

func (c *callInvocation) validate(definition *definition, name string, limit int) error {
	if continued := c.continuation(); continued.Valid() && (continued.Step <= c.reference.Step || uint64(continued.Index) >= uint64(limit)) {
		return ErrInvalidProtocol
	}
	switch progress := c.progress.(type) {
	case *toolCallResult:
		return definition.validateCallResult(name, *progress, "")
	case *inputWait:
		if !progress.Request.Valid() {
			return tool.ErrInvalidInputRequest
		}
	}
	return nil
}

type callProgress interface{ callProgress() }

type resumedCall struct{ position run.EffectPosition }

func (resumedCall) callProgress() {}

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
	if !wire.Reference.Valid() || !jsonwire.ExactlyOne(wire.Continuation.Valid(), wire.Input != nil, wire.Result != nil) {
		return ErrInvalidExecutionState
	}
	var progress callProgress
	switch {
	case wire.Continuation.Valid():
		progress = resumedCall{position: wire.Continuation}
	case wire.Input != nil:
		progress = wire.Input
	default:
		progress = wire.Result
	}
	*c = callInvocation{reference: wire.Reference, progress: progress}
	return nil
}

// A Host may resolve the Effect with any settlement. Admit the result against
// the bound program before advancing the call.
func (c *callInvocation) settle(call chat.ToolCall, completion run.Completion, definition *definition) (run.Failure, error) {
	settled, err := definition.readDelivered(operationToolCall, completion.Outcome)
	if err != nil || settled.failure.Valid() {
		return settled.failure, err
	}
	outcome := settled.result.ToolResult
	if outcome.InputRequest != nil {
		c.progress = newInputWait(c.reference, completion.Effect.Position(), *outcome.InputRequest)
		return run.Failure{}, nil
	}
	if err = definition.validateCallResult(call.Name, *outcome.Completion, outcome.AdvertisementFailure); err != nil {
		return run.Failure{}, err
	}
	c.progress = outcome.Completion
	if outcome.AdvertisementFailure == "" {
		return run.Failure{}, nil
	}
	return FailureToolAdvertisementInvalid.Failure(outcome.AdvertisementFailure), nil
}
