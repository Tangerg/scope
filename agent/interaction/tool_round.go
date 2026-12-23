package interaction

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/internal/strategy/child"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

type toolRound struct {
	Response *chat.Response `json:"response"`
	Calls    []callState    `json:"calls"`
	proposed proposal
}

func newToolRound(response *chat.Response, proposed proposal) *toolRound {
	return &toolRound{Response: response, Calls: make([]callState, 0, len(proposed)), proposed: proposed}
}

func (t *toolRound) finished() bool {
	return len(t.Calls) == len(t.proposed) && !slices.ContainsFunc(t.Calls, func(call callState) bool { return call.Result == nil })
}

func (t *toolRound) start(ctx context.Context, turn run.Turn, effects []run.Effect, tools toolManifest) ([]run.Effect, error) {
	var active activeCalls
	for index, call := range t.Calls {
		if call.Result == nil {
			active.add(t.proposed[index])
		}
	}
	for _, call := range t.proposed[len(t.Calls):] {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !active.admits(call, tools) {
			break
		}
		effect, err := call.effect(tools)
		if err != nil {
			return nil, err
		}
		var started callState
		if call.child == nil {
			started.Reference = turn.NextEffectID(effects).Position()
		}
		active.add(call)
		t.Calls, effects = append(t.Calls, started), append(effects, effect)
	}
	return effects, nil
}

func (t *toolRound) waits() ([]run.Wait, error) {
	var waits []run.Wait
	for _, call := range t.Calls {
		if call.Input == nil {
			continue
		}
		wait, err := call.wait()
		if err != nil {
			return nil, fmt.Errorf("%w: tool input: %w", ErrInvalidExecutionState, err)
		}
		waits = append(waits, wait)
	}
	return waits, nil
}

func (t *toolRound) settle(completion run.Completion, d *definition) (run.Failure, error) {
	settled := completion.Effect.Position()
	index := slices.IndexFunc(t.Calls, func(call callState) bool { return call.running() && call.latest() == settled })
	if index < 0 {
		return run.Failure{}, ErrInvalidProtocol
	}
	delivered, err := d.readDelivered(operationToolCall, completion.Outcome)
	if err != nil || delivered.failure.Valid() {
		return delivered.failure, err
	}
	outcome := delivered.result.ToolResult
	if outcome.InputRequest != nil {
		t.Calls[index].Input = outcome.InputRequest
		return run.Failure{}, nil
	}
	if err := d.validateCallResult(t.proposed[index].Name, *outcome.Completion, outcome.AdvertisementFailure); err != nil {
		return run.Failure{}, err
	}
	t.Calls[index] = callState{Result: outcome.Completion}
	if outcome.AdvertisementFailure != "" {
		return FailureToolAdvertisementInvalid.Failure(outcome.AdvertisementFailure), nil
	}
	return run.Failure{}, nil
}

func (t *toolRound) resume(signal run.Signal, next run.EffectID, tools toolManifest) (run.Effect, error) {
	for index := range t.Calls {
		call := &t.Calls[index]
		if call.Input == nil {
			continue
		}
		key, err := call.waitKey()
		if err != nil {
			return run.Effect{}, err
		}
		if signal.Wait() != key {
			continue
		}
		effect, err := toolDispatch{Call: *t.proposed[index].ToolCall, Resume: &toolResume{
			Reference: call.Reference.ID(next.Process), InputRequest: *call.Input, InputResponse: signal.Payload().JSON(),
		}}.effect(tools)
		if err != nil {
			return run.Effect{}, err
		}
		call.Input, call.Continuation = nil, next.Position()
		return effect, nil
	}
	return run.Effect{}, ErrInvalidProtocol
}

func (t *toolRound) answer(parent, worker run.ProcessID, ending child.Invocation) error {
	key, _ := worker.Key()
	if owner, _ := worker.Parent(); owner != parent {
		return ErrInvalidProtocol
	}
	for index := range t.Calls {
		spec := t.proposed[index].child
		if spec == nil || spec.Key != key || t.Calls[index].Result != nil {
			continue
		}
		result, err := delegateResult(ending)
		if err != nil {
			return err
		}
		t.Calls[index].Result = &result
		return nil
	}
	return ErrInvalidProtocol
}

func (t *toolRound) restore(ctx context.Context, d *definition, sequence uint64, visible toolNames, point run.RestorePoint) error {
	if _, err := d.settle(resultEnvelope{ModelResult: t.Response}); err != nil {
		return fmt.Errorf("%w: model proposal: %w", ErrInvalidExecutionState, err)
	}
	if t.Response.FinishReason != chat.FinishReasonToolCalls {
		return fmt.Errorf("%w: finish reason %q does not execute tool calls", ErrInvalidExecutionState, t.Response.FinishReason)
	}
	proposed, err := d.tools.propose(t.Response.Message, visible)
	if err != nil {
		return fmt.Errorf("%w: model proposal: %w", ErrInvalidExecutionState, err)
	}
	rejection, err := proposed.admit(ctx, d.tools, sequence)
	if err != nil {
		return fmt.Errorf("%w: model proposal: %w", ErrInvalidExecutionState, err)
	}
	if rejection != "" {
		return fmt.Errorf("%w: %s", ErrInvalidExecutionState, rejection)
	}
	if len(t.Calls) > len(proposed) {
		return fmt.Errorf("%w: more calls started than the model proposed", ErrInvalidExecutionState)
	}
	t.proposed = proposed
	return t.validate(ctx, d, point)
}

func (t *toolRound) validate(ctx context.Context, d *definition, point run.RestorePoint) error {
	var active activeCalls
	var last run.EffectPosition
	awaited := make(map[run.EffectPosition]bool, len(t.Calls))
	for index, call := range t.Calls {
		if err := ctx.Err(); err != nil {
			return err
		}
		proposed := t.proposed[index]
		if err := call.validate(proposed, d); err != nil {
			return fmt.Errorf("%w: call %d: %w", ErrInvalidExecutionState, index, err)
		}
		if call.Result != nil {
			continue
		}
		if !active.admits(proposed, d.tools) {
			return fmt.Errorf("%w: call %d started beside a call it cannot overlap", ErrInvalidExecutionState, index)
		}
		active.add(proposed)
		if proposed.child != nil {
			continue
		}
		if call.Reference.Compare(last) <= 0 {
			return fmt.Errorf("%w: call %d was not dispatched after the calls before it", ErrInvalidExecutionState, index)
		}
		last = call.Reference
		for _, position := range [...]run.EffectPosition{call.Reference, call.Continuation} {
			if _, taken := awaited[position]; taken {
				return fmt.Errorf("%w: call %d claims another call's Effect", ErrInvalidExecutionState, index)
			}
			if position.Valid() {
				awaited[position] = call.running() && position == call.latest()
			}
		}
	}
	if active.none() || len(t.Calls) < len(t.proposed) && active.admits(t.proposed[len(t.Calls)], d.tools) {
		return fmt.Errorf("%w: the round has a call to start or a result to report", ErrInvalidExecutionState)
	}
	for id := range point.Effects {
		if !awaited[id.Position()] {
			return fmt.Errorf("%w: no call awaits Effect %v", ErrInvalidExecutionState, id)
		}
		delete(awaited, id.Position())
	}
	for position, missing := range awaited {
		if missing {
			return fmt.Errorf("%w: missing outstanding Effect %v", ErrInvalidExecutionState, position)
		}
	}
	return nil
}

type activeCalls struct {
	tools, delegates int
	exclusive        bool
	resources        map[string]bool
}

func (a *activeCalls) none() bool { return a.tools+a.delegates == 0 }

func (a *activeCalls) add(call proposedCall) {
	if call.child != nil {
		a.delegates++
		return
	}
	a.tools++
	a.exclusive = a.exclusive || !call.concurrent
	if call.resource != "" {
		if a.resources == nil {
			a.resources = make(map[string]bool)
		}
		a.resources[call.resource] = true
	}
}

func (a *activeCalls) admits(call proposedCall, tools toolManifest) bool {
	switch {
	case a.none():
		return true
	case a.exclusive || !call.concurrent || a.resources[call.resource]:
		return false
	case call.child != nil:
		return tools.maxConcurrentDelegates.Allows(uint64(a.delegates), 1)
	default:
		return a.tools < tools.maxConcurrentCalls
	}
}
