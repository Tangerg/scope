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

// ScriptedCall describes one expected Dispatcher call and its deterministic
// stream and outcome. ExpectedEffect is optional; when present, the complete
// immutable Effect must match. The outcome is exactly one of Settlement and
// Error, and either follows the emitted Deltas.
type ScriptedCall struct {
	ExpectedEffect *run.Effect
	// Deltas are emitted in declaration order before the final outcome.
	Deltas     []run.Payload
	Settlement run.Settlement
	// Error makes Dispatch return an indeterminate external error.
	Error error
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
	// Calls are consumed in actual Dispatch order.
	Calls []ScriptedCall
}

// ScriptedDispatcher is a concurrency-safe finite Dispatcher fixture. It
// records every request that reaches script consumption and fails calls made
// beyond or contrary to the configured script.
type ScriptedDispatcher struct {
	mu    sync.Mutex
	calls []ScriptedCall
	// requests records every consumed request; the next scripted call is the
	// one at its length.
	requests []run.EffectRequest
}

// NewScriptedDispatcher copies the script so callers cannot change expectations
// while dispatch is running.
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

// Requests returns consumed Dispatch requests in actual call order, including
// requests that mismatch or exceed the script.
func (s *ScriptedDispatcher) Requests() []run.EffectRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// Remaining returns how many scripted calls no Dispatch has consumed.
func (s *ScriptedDispatcher) Remaining() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return max(len(s.calls)-len(s.requests), 0)
}
