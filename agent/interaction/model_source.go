package interaction

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

const DefaultMaxStreamBytes = 64 << 20

// ModelSource is how an Interaction calls its model: [CallModel] or
// [StreamModel].
type ModelSource interface {
	respond(ctx context.Context, request *chat.Request, emit run.DeltaEmitter) (*chat.Response, error)
	validate() error
	streamLimit() int
	supportsDiscovery(chat.ToolDiscoveryMode) bool
}

type callModel struct{ model chat.Model }

func CallModel(model chat.Model) ModelSource { return callModel{model: model} }

func (c callModel) respond(ctx context.Context, request *chat.Request, _ run.DeltaEmitter) (response *chat.Response, err error) {
	defer recoverModelPanic("chat.Model.Call", &err)
	return c.model.Call(ctx, request)
}

func (c callModel) validate() error {
	if lo.IsNil(c.model) {
		return fmt.Errorf("%w: model is nil", ErrInvalidConfig)
	}
	return nil
}

func (callModel) streamLimit() int { return 0 }

func (c callModel) supportsDiscovery(mode chat.ToolDiscoveryMode) bool {
	support, ok := c.model.(chat.ToolDiscoverySupport)
	return ok && support.SupportsToolDiscovery(mode)
}

type StreamModelConfig struct {
	Streamer chat.Streamer
	// MaxStreamBytes bounds the encoded size of all deltas of one response.
	// Zero selects DefaultMaxStreamBytes.
	MaxStreamBytes int
}

type streamModel struct {
	streamer       chat.Streamer
	maxStreamBytes int
}

// StreamModel accumulates each response from a stream and publishes every delta
// as it arrives.
func StreamModel(config StreamModelConfig) ModelSource {
	limit := config.MaxStreamBytes
	if limit == 0 {
		limit = DefaultMaxStreamBytes
	}
	return streamModel{streamer: config.Streamer, maxStreamBytes: limit}
}

func (s streamModel) validate() error {
	if lo.IsNil(s.streamer) {
		return fmt.Errorf("%w: streamer is nil", ErrInvalidConfig)
	}
	if s.maxStreamBytes < 0 {
		return fmt.Errorf("%w: MaxStreamBytes must not be negative", ErrInvalidConfig)
	}
	return nil
}

func (s streamModel) streamLimit() int { return s.maxStreamBytes }

func (s streamModel) supportsDiscovery(mode chat.ToolDiscoveryMode) bool {
	support, ok := s.streamer.(chat.ToolDiscoverySupport)
	return ok && support.SupportsToolDiscovery(mode)
}

func (s streamModel) respond(ctx context.Context, request *chat.Request, emit run.DeltaEmitter) (*chat.Response, error) {
	return chat.Collect(func(admit func(*chat.ResponseDelta, error) bool) {
		if err := s.forward(ctx, request, emit, admit); err != nil {
			admit(nil, err)
		}
	})
}

func (s streamModel) forward(ctx context.Context, request *chat.Request, emit run.DeltaEmitter, admit func(*chat.ResponseDelta, error) bool) (err error) {
	defer recoverModelPanic("chat.Streamer.Stream", &err)
	sequence := s.streamer.Stream(ctx, request)
	if sequence == nil {
		return chat.ErrNilStream
	}
	remaining := s.maxStreamBytes
	for delta, err := range sequence {
		if err != nil {
			return err
		}
		payload, err := encodeModelResponseDelta(delta)
		if err != nil {
			return err
		}
		if payload.Size() > remaining {
			return ErrModelStreamTooLarge
		}
		if !admit(delta, nil) {
			return nil
		}
		remaining -= payload.Size()
		emit(payload)
	}
	return nil
}

func recoverModelPanic(operation string, target *error) {
	if recovered := recover(); recovered != nil {
		*target = &invocation.Failure{Kind: invocation.FailureUnknown, Cause: &run.CallbackPanicError{Operation: operation, Value: recovered}}
	}
}
