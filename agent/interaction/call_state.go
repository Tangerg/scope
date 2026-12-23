package interaction

import (
	"strconv"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/tool"
)

const toolInputWaitPrefix = "tool.input."

type callState struct {
	Reference    run.EffectPosition `json:"reference,omitzero"`
	Continuation run.EffectPosition `json:"continuation,omitzero"`
	Input        *tool.InputRequest `json:"input,omitzero"`
	Result       *toolCallResult    `json:"result,omitzero"`
}

func (c callState) latest() run.EffectPosition {
	if c.Continuation.Valid() {
		return c.Continuation
	}
	return c.Reference
}

func (c callState) running() bool { return c.Input == nil && c.Result == nil }

func (c callState) waitKey() (run.WaitKey, error) {
	asked := c.latest()
	return run.ParseWaitKey(toolInputWaitPrefix + strconv.FormatUint(asked.Step, 10) + "." + strconv.FormatUint(uint64(asked.Index), 10))
}

func (c callState) wait() (run.Wait, error) {
	key, err := c.waitKey()
	if err != nil {
		return run.Wait{}, err
	}
	question, err := run.ParsePayload(c.Input.Prompt())
	if err != nil {
		return run.Wait{}, err
	}
	return run.Wait{Key: key, Question: question, AnswerSchema: c.Input.ResponseSchema(), MaxAnswerBytes: tool.MaxInputBytes}, nil
}

func (c callState) validate(call proposedCall, d *definition) error {
	switch {
	case c.Result != nil:
		if c != (callState{Result: c.Result}) {
			return ErrInvalidProtocol
		}
		return d.validateCallResult(call.Name, *c.Result, "")
	case call.child != nil:
		if c != (callState{}) {
			return ErrInvalidProtocol
		}
		return nil
	case c.Continuation.Valid() && c.Continuation.Step <= c.Reference.Step:
		return ErrInvalidProtocol
	case c.Input != nil && !c.Input.Valid():
		return tool.ErrInvalidInputRequest
	default:
		return nil
	}
}
