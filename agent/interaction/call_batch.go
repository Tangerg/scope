package interaction

import (
	"context"
	"fmt"
	"strconv"

	"github.com/Tangerg/scope/agent/internal/jsonwire"
	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// callKind is whether a batch runs Tools or Delegates. It is derived from the
// definition and the batch's calls, never stored, so a restored batch cannot
// claim a kind its calls contradict.
type callKind uint8

const (
	callTool callKind = iota
	callDelegate
)

const toolInputWaitPrefix = "tool.input."

// inputWait names the answer to one settled request. A continuation that asks
// again has another EffectID and therefore cannot accept a retry of an old answer.
type inputWait struct {
	Effect  run.EffectID      `json:"effect"`
	Request tool.InputRequest `json:"request"`
}

func (i inputWait) key() (run.WaitKey, error) {
	return run.ParseWaitKey(toolInputWaitPrefix + strconv.FormatUint(i.Effect.Step, 10) + "." + strconv.FormatUint(uint64(i.Effect.Index), 10))
}

func (i inputWait) wait() (run.Wait, error) {
	key, err := i.key()
	if err != nil {
		return run.Wait{}, err
	}
	question, err := run.ParsePayload(i.Request.Prompt())
	if err != nil {
		return run.Wait{}, err
	}
	return run.Wait{Key: key, Question: question, AnswerSchema: i.Request.ResponseSchema(), MaxAnswerBytes: tool.MaxInputBytes}, nil
}

// Only the answer to this wait can declare the continuation of its original call.
func (i *inputWait) resume(call chat.ToolCall, reference run.EffectID, signal run.Signal, tools toolManifest) (run.Effect, bool, error) {
	if i == nil {
		return run.Effect{}, false, nil
	}
	key, err := i.key()
	if err != nil || signal.Wait != key {
		return run.Effect{}, false, err
	}
	effect, err := toolDispatchRequest{Call: call, Resume: &toolResume{Reference: reference, InputRequest: i.Request, InputResponse: signal.Payload.JSON()}}.effect(tools)
	if err != nil {
		return run.Effect{}, false, err
	}
	return effect, true, nil
}

type callInvocation struct {
	Reference run.EffectID      `json:"reference"`
	Pending   *run.EffectID     `json:"pending,omitzero"`
	Input     *inputWait        `json:"input,omitzero"`
	Child     *child.Invocation `json:"child,omitzero"`
	Result    *toolCallResult   `json:"result,omitzero"`
}

// acceptDelegate applies the delegated child's messages; once the child is
// rejected or terminates, its outcome becomes the call's result.
func (c *callInvocation) acceptDelegate(message run.Message) (bool, error) {
	matched, err := c.Child.Accept(message)
	if err != nil || !matched {
		return matched, err
	}
	switch {
	case c.Child.Rejection != nil:
		*c = callInvocation{Reference: c.Reference, Result: new(rejectedDelegateStartResult(*c.Child.Rejection))}
	case c.Child.Termination != nil:
		result, err := delegateCallResult(*c.Child.Termination)
		if err != nil {
			return false, err
		}
		*c = callInvocation{Reference: c.Reference, Result: &result}
	}
	return true, nil
}

// acceptAnswer turns the answer to this call's open question into the Effect
// that resumes the tool under the call's original reference.
func (c *callInvocation) acceptAnswer(call chat.ToolCall, signal run.Signal, next run.EffectID, tools toolManifest) (run.Effect, bool, error) {
	effect, matched, err := c.Input.resume(call, c.Reference, signal, tools)
	if err != nil || !matched {
		return run.Effect{}, false, err
	}
	*c = callInvocation{Reference: c.Reference, Pending: new(next)}
	return effect, true, nil
}

// acceptToolSettlement records the outcome of the call's pending Effect: a
// question, a result, or the definite dispatch failure that ends the
// interaction. A Host may resolve the Effect with any settlement, so the
// completed result is admitted here against the bound program.
func (c *callInvocation) acceptToolSettlement(call chat.ToolCall, completion run.Completion, definition *definition) (bool, *run.Failure, error) {
	if c.Pending == nil || completion.Effect != *c.Pending {
		return false, nil, nil
	}
	envelope, failure, err := definition.decodeSettlement(operationToolCall, completion.Outcome)
	if err != nil {
		return true, nil, err
	}
	if failure.Valid() {
		return true, &failure, nil
	}
	outcome := envelope.ToolResult
	if outcome.InputRequest != nil {
		*c = callInvocation{Reference: c.Reference, Input: &inputWait{Effect: completion.Effect, Request: *outcome.InputRequest}}
		return true, nil, nil
	}
	if err = definition.validateCallResult(call.Name, *outcome.Completion, outcome.AdvertisementFailure); err != nil {
		return true, nil, err
	}
	*c = callInvocation{Reference: c.Reference, Result: outcome.Completion}
	if outcome.AdvertisementFailure == "" {
		return true, nil, nil
	}
	advertisement, err := run.NewFailure(FailureToolAdvertisementInvalid.Kind(), FailureToolAdvertisementInvalid.Code(), outcome.AdvertisementFailure)
	return true, &advertisement, err
}

// validate admits the call's current state and returns the only additional
// identity it can own: a tool continuation issued after its original Effect.
func (c callInvocation) validate(kind callKind, call chat.ToolCall, sequence uint64) (run.EffectID, error) {
	if !jsonwire.ExactlyOne(c.Pending != nil, c.Input != nil, c.Child != nil, c.Result != nil) {
		return run.EffectID{}, ErrInvalidExecutionState
	}
	if c.Result != nil {
		return run.EffectID{}, nil
	}
	if kind == callDelegate {
		return run.EffectID{}, c.validateDelegate(call, sequence)
	}
	var effect run.EffectID
	switch {
	case c.Pending != nil:
		effect = *c.Pending
	case c.Input != nil && c.Input.Request.Valid():
		effect = c.Input.Effect
	default:
		return run.EffectID{}, ErrInvalidExecutionState
	}
	if effect == c.Reference {
		return run.EffectID{}, nil
	}
	if effect.Process != c.Reference.Process || effect.Step <= c.Reference.Step {
		return run.EffectID{}, ErrInvalidExecutionState
	}
	return effect, nil
}

func (c callInvocation) validateDelegate(call chat.ToolCall, sequence uint64) error {
	if c.Child == nil {
		return ErrInvalidExecutionState
	}
	if c.Child.Request != nil && *c.Child.Request == c.Reference {
		return nil
	}
	if c.Child.Process == nil {
		return ErrInvalidExecutionState
	}
	if parent, _ := c.Child.Process.Parent(); parent != c.Reference.Process {
		return ErrInvalidExecutionState
	}
	expected, err := DelegateChildKey(sequence, call)
	if err != nil {
		return fmt.Errorf("%w: delegated identity: %w", ErrInvalidExecutionState, err)
	}
	if actual, _ := c.Child.Process.Key(); actual != expected {
		return ErrInvalidExecutionState
	}
	return nil
}

type callBatch struct {
	// Only calls that have acquired an Effect own recovery state. The window
	// is a view of the immutable proposal, rebuilt once when opening or restoring.
	Invocations []callInvocation `json:"invocations"`
	window      []chat.ToolCall
}

func (c callBatch) active() int {
	count := 0
	for _, invocation := range c.Invocations {
		if invocation.Result == nil {
			count++
		}
	}
	return count
}

// An open batch must fill the concurrency limit while calls remain unstarted.
func (c callBatch) validate(ctx context.Context, definition *definition, sequence uint64) error {
	count, started := len(c.window), len(c.Invocations)
	kind := definition.callKind(c.window[0])
	limit := definition.concurrencyLimit(kind, count)
	active := c.active()
	if started > count || active == 0 || active > limit || started < count && active < limit {
		return ErrInvalidExecutionState
	}
	// The first Step fills every available slot, for Tools and Delegates
	// alike. Later Steps may resume Tools before declaring more calls.
	first := c.Invocations[0].Reference
	if !first.Valid() {
		return ErrInvalidExecutionState
	}
	var continuations map[run.EffectID]struct{}
	for index, invocation := range c.Invocations {
		if err := ctx.Err(); err != nil {
			return err
		}
		id := invocation.Reference
		if index < limit {
			expected := first
			expected.Index = uint32(index)
			if id != expected {
				return ErrInvalidExecutionState
			}
		} else if uint64(id.Index) >= uint64(limit) || !c.Invocations[index-1].Reference.Precedes(id) {
			return ErrInvalidExecutionState
		}
		// References are strictly ordered. A continuation follows its
		// own reference, so it can collide only with another continuation
		// or with a reference yet to be visited.
		if _, claimed := continuations[id]; claimed {
			return ErrInvalidExecutionState
		}
		call := c.window[index]
		continued, err := invocation.validate(kind, call, sequence)
		if err != nil {
			return err
		}
		if continued.Valid() {
			if _, claimed := continuations[continued]; claimed || uint64(continued.Index) >= uint64(limit) {
				return ErrInvalidExecutionState
			}
			if continuations == nil {
				continuations = make(map[run.EffectID]struct{})
			}
			continuations[continued] = struct{}{}
		}
		if invocation.Result != nil {
			if err := definition.validateCallResult(call.Name, *invocation.Result, ""); err != nil {
				return fmt.Errorf("%w: call result: %w", ErrInvalidExecutionState, err)
			}
		}
	}
	return nil
}

func (c callBatch) waits() ([]run.Wait, error) {
	var waits []run.Wait
	for _, invocation := range c.Invocations {
		if invocation.Input == nil {
			continue
		}
		wait, err := invocation.Input.wait()
		if err != nil {
			return nil, fmt.Errorf("%w: tool input: %w", ErrInvalidExecutionState, err)
		}
		waits = append(waits, wait)
	}
	return waits, nil
}
