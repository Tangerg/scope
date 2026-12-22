package interaction

import (
	"fmt"
	"reflect"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// messageChange derives a message list from the one recorded before it, so a
// log holds each message once instead of once per later model call.
type messageChange struct {
	// Keep counts the leading messages of the base that stay.
	Keep     uint64         `json:"keep,omitzero"`
	Messages []chat.Message `json:"messages,omitempty"`
}

func changeMessages(base, next []chat.Message) messageChange {
	if len(next) >= len(base) && reflect.DeepEqual(base, next[:len(base)]) {
		return messageChange{Keep: uint64(len(base)), Messages: next[len(base):]}
	}
	keep := 0
	for keep < min(len(base), len(next)) && sameMessage(base[keep], next[keep]) {
		keep++
	}
	return messageChange{Keep: uint64(keep), Messages: next[keep:]}
}

// Recovery compares the recorded change with one computed from restored
// messages, so equality must be that of the canonical encoding.
func sameMessage(a, b chat.Message) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	left, err := run.EncodePayload(a)
	if err != nil {
		return false
	}
	right, err := run.EncodePayload(b)
	return err == nil && left.Equal(right)
}

func (m messageChange) apply(base []chat.Message) ([]chat.Message, error) {
	if m.Keep > uint64(len(base)) || m.Keep == 0 && len(m.Messages) == 0 {
		return nil, fmt.Errorf("%w: a context change keeps %d of %d messages and adds %d", ErrInvalidProtocol, m.Keep, len(base), len(m.Messages))
	}
	return append(slices.Clip(base[:m.Keep]), m.Messages...), nil
}

// offering is what a model request carries besides its messages.
type offering struct {
	Options   chat.Options        `json:"options,omitzero"`
	Tools     []tool.Definition   `json:"tools,omitempty"`
	Discovery *chat.ToolDiscovery `json:"tool_discovery,omitzero"`
}

func (o offering) request(messages []chat.Message) *chat.Request {
	return &chat.Request{Messages: messages, Tools: o.Tools, Discovery: o.Discovery, Options: o.Options}
}

// contextChange records how a dispatch moved the retained conversation since
// the previous dispatch of its process. An absent offering is unchanged.
type contextChange struct {
	messageChange
	Offering *offering `json:"offering,omitzero"`
}

// preparedRecord is a PreparedContext as its settlement holds it: Context
// changes the conversation the preparation received, and Request changes the
// resulting conversation for one call.
type preparedRecord struct {
	Context    *messageChange `json:"context,omitzero"`
	Request    *requestChange `json:"request,omitzero"`
	Annotation run.Payload    `json:"annotation,omitzero"`
}

type requestChange struct {
	messageChange
	Options chat.Options `json:"options,omitzero"`
}

func (p preparedRecord) resolve(offered []chat.Message) (PreparedContext, error) {
	prepared := PreparedContext{Annotation: p.Annotation}
	if p.Context != nil {
		messages, err := p.Context.apply(offered)
		if err != nil {
			return PreparedContext{}, err
		}
		prepared.Messages, offered = messages, messages
	}
	if p.Request != nil {
		messages, err := p.Request.apply(offered)
		if err != nil {
			return PreparedContext{}, err
		}
		prepared.Request = &Input{Messages: messages, Options: p.Request.Options}
	}
	return prepared, nil
}

// recordedContext folds the dispatches of one process back into the requests
// they stand for.
type recordedContext struct {
	messages []chat.Message
	offering *offering
	ready    *readyPreparation
}

// Only the next dispatch can use a settled preparation. Steering may discard
// it, and then that dispatch starts from the conversation it was offered.
type readyPreparation struct {
	effect   run.EffectPosition
	sequence uint64
	context  PreparedContext
}

func (r *recordedContext) advance(base []chat.Message, change contextChange) error {
	messages, err := change.apply(base)
	if err != nil {
		return err
	}
	if change.Offering != nil {
		r.offering = change.Offering
	}
	if r.offering == nil {
		return fmt.Errorf("%w: the first dispatch records no offering", ErrInvalidProtocol)
	}
	r.messages, r.ready = messages, nil
	return nil
}

func (r *recordedContext) prepared(effect run.EffectPosition, sequence uint64, record preparedRecord) (PreparedContext, error) {
	prepared, err := record.resolve(r.messages)
	if err != nil {
		return PreparedContext{}, err
	}
	r.ready = &readyPreparation{effect: effect, sequence: sequence, context: prepared}
	return prepared, nil
}

// request advances by a model call and returns the request it sent.
func (r *recordedContext) request(call modelDispatch) (*chat.Request, error) {
	base := r.messages
	var once *Input
	if call.PreparedBy.Valid() {
		ready := r.ready
		if ready == nil || ready.effect != call.PreparedBy || ready.sequence != call.Sequence {
			return nil, fmt.Errorf("%w: model call does not consume its preparation", ErrInvalidProtocol)
		}
		if ready.context.Messages != nil {
			base = ready.context.Messages
		}
		once = ready.context.Request
	}
	if err := r.advance(base, call.Context); err != nil {
		return nil, err
	}
	sent := r.offering.request(r.messages)
	if once != nil {
		sent.Messages, sent.Options = once.Messages, once.Options
	}
	return sent, nil
}

// ModelRequests rebuilds the request behind each model call that log records
// for the given Interaction Programs. A dispatch records only what changed in
// its process's conversation, so this needs the history from its Start. The
// requests share their values; clone one before changing it.
func ModelRequests(log run.Log, interactions ...run.ProgramRef) (map[run.EffectID]*chat.Request, error) {
	if !log.Complete() {
		return nil, fmt.Errorf("%w: model requests require the complete history", ErrInvalidProtocol)
	}
	requests := make(map[run.EffectID]*chat.Request)
	contexts := make(map[run.ProcessID]*recordedContext)
	preparations := make(map[run.EffectID]uint64)
	for _, entry := range log.Entries {
		if start, ok := entry.Start(); ok && slices.Contains(interactions, start.Program) {
			contexts[start.Process] = new(recordedContext)
			continue
		}
		switch record := entry.Record.(type) {
		case run.Stepped:
			context := contexts[record.Process]
			if context == nil {
				continue
			}
			for intent := range record.Intents() {
				if intent.Effect.Target() != run.EffectTargetDispatcher {
					continue
				}
				envelope, err := decodeEffect(intent.Effect.Payload())
				if err != nil {
					return nil, err
				}
				switch {
				case envelope.Preparation != nil:
					preparations[intent.ID] = envelope.Preparation.Sequence
					err = context.advance(context.messages, envelope.Preparation.Context)
				case envelope.ModelCall != nil:
					requests[intent.ID], err = context.request(*envelope.ModelCall)
				}
				if err != nil {
					return nil, fmt.Errorf("model request %s: %w", intent.ID, err)
				}
			}
		case run.EffectSettled:
			sequence, found := preparations[record.ID]
			if !found || record.Outcome.Status() != run.SettlementStatusSucceeded {
				continue
			}
			result, err := operationPrepare.decodeResult(record.Outcome.Payload())
			if err != nil {
				return nil, err
			}
			if _, err := contexts[record.ID.Process].prepared(record.ID.Position(), sequence, *result.Prepared); err != nil {
				return nil, fmt.Errorf("preparation %s: %w", record.ID, err)
			}
		}
	}
	return requests, nil
}
