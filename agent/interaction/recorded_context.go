package interaction

import (
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

type messageChange struct {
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

type offering struct {
	Options   chat.Options        `json:"options,omitzero"`
	Tools     []tool.Definition   `json:"tools,omitempty"`
	Discovery *chat.ToolDiscovery `json:"tool_discovery,omitzero"`
}

func (o offering) request(messages []chat.Message) *chat.Request {
	return &chat.Request{Messages: messages, Tools: o.Tools, Discovery: o.Discovery, Options: o.Options}
}

type contextChange struct {
	messageChange
	Correction string    `json:"correction,omitzero"`
	Offering   *offering `json:"offering,omitzero"`
}

func correctionMessage(correction string) chat.Message {
	return chat.NewUserMessage(chat.NewTextPart(correction))
}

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

type recordedContext struct {
	messages   []chat.Message
	correction string
	disclosed  toolNames
	offered    bool
}

func declaredContext(d *definition, declared Input) recordedContext {
	return recordedContext{messages: declared.Messages, disclosed: d.tools.disclosed(declared.Messages), offered: true}
}

func (r *recordedContext) declare(d *definition, next Input) contextChange {
	change := contextChange{messageChange: changeMessages(r.messages, next.Messages), Correction: r.correction}
	declared := declaredContext(d, next)
	if !r.offered || d.tools.discovery == nil && !maps.Equal(r.disclosed, declared.disclosed) {
		change.Offering = new(d.offering(next))
	}
	*r = declared
	return change
}
