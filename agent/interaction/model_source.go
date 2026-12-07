package interaction

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/invocation"
)

// DefaultMaxStreamDeltaBytes keeps stream admission bounded independently of
// the final settlement size, including streams that never finish.
const DefaultMaxStreamDeltaBytes = 64 << 20

// ModelSource is how an Interaction obtains each model response. CallModel and
// StreamModel are its only forms, so a configuration names exactly one way to
// reach the model and carries only the settings that way uses.
type ModelSource interface {
	respond(ctx context.Context, request *chat.Request, emit run.DeltaEmitter) (*chat.Response, error)
	validate() error
	// streamLimit is zero for a source that does not stream.
	streamLimit() int
	supportsDiscovery(chat.ToolDiscoveryMode) bool
}

type callModel struct{ model chat.Model }

// CallModel obtains each response from one complete model call.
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
	// MaxDeltaBytes bounds cumulative Scope-encoded ModelResponseDelta payloads
	// before accumulation, independently of MaxResponseBytes. Zero uses
	// DefaultMaxStreamDeltaBytes.
	MaxDeltaBytes int
}

type streamModel struct {
	streamer      chat.Streamer
	maxDeltaBytes int
}

// StreamModel obtains each response by accumulating a stream whose deltas the
// Runtime publishes as they arrive.
func StreamModel(config StreamModelConfig) ModelSource {
	limit := config.MaxDeltaBytes
	if limit == 0 {
		limit = DefaultMaxStreamDeltaBytes
	}
	return streamModel{streamer: config.Streamer, maxDeltaBytes: limit}
}

func (s streamModel) validate() error {
	if lo.IsNil(s.streamer) {
		return fmt.Errorf("%w: streamer is nil", ErrInvalidConfig)
	}
	if s.maxDeltaBytes < 0 {
		return fmt.Errorf("%w: MaxDeltaBytes must not be negative", ErrInvalidConfig)
	}
	return nil
}

func (s streamModel) streamLimit() int { return s.maxDeltaBytes }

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

// The byte budget applies before Core retains a delta. Observation follows
// admission so an invalid or over-budget frame never reaches a consumer.
func (s streamModel) forward(ctx context.Context, request *chat.Request, emit run.DeltaEmitter, admit func(*chat.ResponseDelta, error) bool) (err error) {
	defer recoverModelPanic("chat.Streamer.Stream", &err)
	sequence := s.streamer.Stream(ctx, request)
	if sequence == nil {
		return chat.ErrNilStream
	}
	remaining := s.maxDeltaBytes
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
