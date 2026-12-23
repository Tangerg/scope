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
		effect, err := call.start(tools)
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
			return nil, fmt.Errorf("%w: tool input: %w", ErrInvalidProtocol, err)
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
	if err := d.validateResultOutput(t.proposed[index].Call.Name, *outcome.Completion); err != nil {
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
		effect, err := t.proposed[index].resume(tools, call.Reference.ID(next.Process), toolResume{
			InputRequest: *call.Input, InputResponse: signal.Payload().JSON(),
		})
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

func (t *toolRound) restore(ctx context.Context, tools toolManifest, sequence uint64, messages []chat.Message) error {
	t.proposed = newProposal(sequence, t.Response.Message)
	rejection, err := t.proposed.admit(ctx, tools, messages)
	if err == nil && rejection != "" {
		err = fmt.Errorf("%w: %s", ErrInvalidProtocol, rejection)
	}
	return err
}

type activeCalls struct {
	tools, delegates int
	exclusive        bool
	resources        map[string]bool
}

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
	case a.tools+a.delegates == 0:
		return true
	case a.exclusive || !call.concurrent || a.resources[call.resource]:
		return false
	case call.child != nil:
		return tools.maxConcurrentDelegates.Allows(uint64(a.delegates), 1)
	default:
		return a.tools < tools.maxConcurrentCalls
	}
}
