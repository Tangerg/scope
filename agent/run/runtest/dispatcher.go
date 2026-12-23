package runtest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/Tangerg/scope/agent/run"
)

var (
	ErrInvalidDispatchScript = errors.New("runtest: invalid dispatch script")
	ErrUnexpectedDispatch    = errors.New("runtest: unexpected dispatch")
	ErrEffectMismatch        = errors.New("runtest: effect does not match script")
)

// ScriptedCall is one expected dispatch. Its result is either Settlement or
// Error. If ExpectedEffect is valid, the Effect must equal it.
type ScriptedCall struct {
	ExpectedEffect *run.Effect
	// Deltas are emitted in order, before the result.
	Deltas     []run.Payload
	Settlement run.Settlement
	Error      error
}

func (s ScriptedCall) validate() error {
	if s.ExpectedEffect != nil && !s.ExpectedEffect.Valid() {
		return run.ErrInvalidEffect
	}
	for index, delta := range s.Deltas {
		if !delta.Valid() {
			return fmt.Errorf("deltas[%d]: %w", index, run.ErrInvalidPayload)
		}
	}
	if s.Settlement.Valid() == (s.Error != nil) {
		return errors.New("exactly one of a valid Settlement and Error is required")
	}
	return nil
}

func (s ScriptedCall) clone() ScriptedCall {
	if s.ExpectedEffect != nil {
		s.ExpectedEffect = new(*s.ExpectedEffect)
	}
	s.Deltas = slices.Clone(s.Deltas)
	return s
}

func (s ScriptedCall) answer(request run.EffectRequest, emit run.DeltaEmitter) (run.Settlement, error) {
	if s.ExpectedEffect != nil && !s.ExpectedEffect.Equal(request.Effect()) {
		return run.Settlement{}, ErrEffectMismatch
	}
	for _, delta := range s.Deltas {
		emit(delta)
	}
	return s.Settlement, s.Error
}

type ScriptedDispatcherConfig struct {
	// Calls are used in the order of the dispatches.
	Calls []ScriptedCall
}

// ScriptedDispatcher fails a dispatch that does not match its script or comes
// after the end of it. It is safe for concurrent use.
type ScriptedDispatcher struct {
	mu       sync.Mutex
	calls    []ScriptedCall
	requests []run.EffectRequest
}

func NewScriptedDispatcher(config ScriptedDispatcherConfig) (*ScriptedDispatcher, error) {
	calls := make([]ScriptedCall, len(config.Calls))
	for index, call := range config.Calls {
		if err := call.validate(); err != nil {
			return nil, fmt.Errorf("%w: Calls[%d]: %w", ErrInvalidDispatchScript, index, err)
		}
		calls[index] = call.clone()
	}
	return &ScriptedDispatcher{calls: calls}, nil
}

func (s *ScriptedDispatcher) Dispatch(ctx context.Context, request run.EffectRequest, emit run.DeltaEmitter) (run.Settlement, error) {
	if err := ctx.Err(); err != nil {
		return run.Settlement{}, err
	}
	call, err := s.consume(request)
	if err != nil {
		return run.Settlement{}, err
	}
	return call.answer(request, emit)
}

func (s *ScriptedDispatcher) consume(request run.EffectRequest) (ScriptedCall, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := len(s.requests)
	s.requests = append(s.requests, request)
	if next >= len(s.calls) {
		return ScriptedCall{}, ErrUnexpectedDispatch
	}
	return s.calls[next], nil
}

// Requests returns the requests in the order of the dispatches, including
// failed ones.
func (s *ScriptedDispatcher) Requests() []run.EffectRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Remaining returns the number of scripted calls not used yet.
func (s *ScriptedDispatcher) Remaining() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return max(len(s.calls)-len(s.requests), 0)
}
