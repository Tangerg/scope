package run

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/internal/enum"
	"github.com/Tangerg/scope/agent/internal/jsonwire"
)

type ReplayPolicy string

const (
	ReplayPolicyInvalid      ReplayPolicy = ""
	ReplayPolicyNever        ReplayPolicy = "never"
	ReplayPolicySameIdentity ReplayPolicy = "same_identity"
)

func (r ReplayPolicy) Valid() bool { return r == ReplayPolicyNever || r == ReplayPolicySameIdentity }

func (r ReplayPolicy) String() string { return enum.String(r) }

type EffectPolicy struct {
	Replay               ReplayPolicy  `json:"replay"`
	RequiredCapabilities CapabilitySet `json:"required_capabilities" jsonwire:"required"`
}

func (e EffectPolicy) Valid() bool { return e.Replay.Valid() }

func (e EffectPolicy) Equal(other EffectPolicy) bool {
	return e.Replay == other.Replay && e.RequiredCapabilities.Equal(other.RequiredCapabilities)
}

func (e *EffectPolicy) UnmarshalJSON(data []byte) error {
	type wire EffectPolicy
	value, err := jsonwire.Decode[wire](data)
	if err != nil {
		return err
	}
	candidate := EffectPolicy(value)
	if !candidate.Valid() {
		return ErrInvalidEffect
	}
	*e = candidate
	return nil
}

type EffectRequest struct {
	id      EffectID
	epoch   Epoch
	program ProgramRef
	effect  Effect
	operand any
}

func (e EffectRequest) ID() EffectID           { return e.id }
func (e EffectRequest) Epoch() Epoch           { return e.epoch }
func (e EffectRequest) ProgramRef() ProgramRef { return e.program }
func (e EffectRequest) Effect() Effect         { return e.effect }

// Operand returns what the Execution supplied as an [OperandSource]. It is nil
// outside a dispatch.
func (e EffectRequest) Operand() any { return e.operand }

func (e EffectRequest) Valid() bool {
	return e.id.Valid() && e.epoch > 0 && e.program.Valid() && e.effect.Valid()
}

// DeltaEmitter publishes progress of the Effect being dispatched. It is never
// nil and drops what no Host receives.
type DeltaEmitter func(Payload)

func discardDelta(Payload) {}

// Dispatcher performs the dispatcher Effects of a Program. The Runtime calls
// it, also concurrently, only with Effects that Program declared.
//
// An error leaves the outcome Unknown. If the writer stops, the context is
// canceled with the cause [ErrWriterStopped]. That is no outcome of the process,
// so a Dispatcher never settles an error for which [IsWriterStop] is true as a
// failure.
type Dispatcher interface {
	Dispatch(ctx context.Context, request EffectRequest, emit DeltaEmitter) (Settlement, error)
}

// IsWriterStop reports whether err comes from the end of ctx, the context of a
// dispatch, because the writer stopped.
func IsWriterStop(ctx context.Context, err error) bool {
	stopped := context.Cause(ctx)
	return errors.Is(stopped, ErrWriterStopped) && (errors.Is(err, ctx.Err()) || errors.Is(err, stopped))
}

type DispatcherFunc func(ctx context.Context, request EffectRequest, emit DeltaEmitter) (Settlement, error)

func (d DispatcherFunc) Dispatch(ctx context.Context, request EffectRequest, emit DeltaEmitter) (Settlement, error) {
	return d(ctx, request, emit)
}

// DispatchMiddleware decorates a Dispatcher; see Config.DispatchMiddlewares. It
// may do I/O, change the context, or settle an Effect without calling next. It
// can run several times for one EffectID, because an Effect can be dispatched
// again.
type DispatchMiddleware func(next Dispatcher) Dispatcher

func decorate(dispatcher Dispatcher, middlewares []DispatchMiddleware) Dispatcher {
	for index, middleware := range slices.Backward(middlewares) {
		if middleware == nil {
			continue
		}
		if dispatcher = middleware(dispatcher); lo.IsNil(dispatcher) {
			err := fmt.Errorf("%w: DispatchMiddlewares[%d] returned no Dispatcher", ErrInvalidConfig, index)
			return DispatcherFunc(func(context.Context, EffectRequest, DeltaEmitter) (Settlement, error) { return Settlement{}, err })
		}
	}
	return dispatcher
}
