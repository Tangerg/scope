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

// messageChange derives a message list from the one the log establishes before
// it, so a log holds each message once.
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

// contextChange records how a dispatch moved the retained conversation from
// its recordedContext. An absent offering is unchanged.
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

// recordedContext is the conversation the log establishes: what the latest
// dispatch retained, then every response, result and steering message recorded
// since. A reader folds the same facts into the same messages.
type recordedContext struct {
	messages []chat.Message
	// visible is the disclosure behind the latest offering, if offered.
	visible toolNames
	offered bool
}

// declare records next as a change to r, which then holds next.
func (r *recordedContext) declare(d *definition, next workingContext) contextChange {
	change := contextChange{messageChange: changeMessages(r.messages, next.Messages)}
	if !r.offered || d.tools.discovery == nil && !maps.Equal(r.visible, next.visible) {
		change.Offering = new(d.offering(next))
	}
	*r = recordedContext{messages: next.Messages, visible: next.visible, offered: true}
	return change
}
