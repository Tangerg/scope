package interaction

import (
	"context"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

// A proposal indexes the immutable assistant message. The index and its
// admission belong to this execution or history fold and never cross the wire.
type proposal struct {
	message *chat.Message
	calls   []proposedCall
}

type proposedCall struct {
	*chat.ToolCall
	invocation tool.Invocation
	child      *run.ChildSpec
}

func indexProposal(message *chat.Message) proposal {
	p := proposal{message: message}
	if message == nil {
		return p
	}
	for index := range message.Parts {
		part := &message.Parts[index]
		if part.Kind == chat.PartToolCall {
			p.calls = append(p.calls, proposedCall{ToolCall: part.ToolCall})
		}
	}
	return p
}

// rejectedBatch tells the model that one refused call kept every call of its
// proposal from running, after the reason it can act on.
func rejectedBatch(reason string) string { return reason + "; no call in this batch ran" }

// A disclosure can authorize only later calls in the proposal. No sibling
// executes until the whole proposal has been admitted.
func (p *proposal) admit(ctx context.Context, d *definition, sequence uint64, visible toolNames) (string, error) {
	if p.message == nil {
		return "", nil
	}
	var disclosed toolNames
	var rejection string
	calls := p.calls
	for index := range p.message.Parts {
		part := &p.message.Parts[index]
		switch part.Kind {
		case chat.PartDiscovery:
			if err := d.tools.discloseHosted(part.Discovery, &disclosed); err != nil {
				return "", err
			}
		case chat.PartToolCall:
			if rejection != "" {
				continue
			}
			if err := ctx.Err(); err != nil {
				return "", err
			}
			call := &calls[0]
			calls = calls[1:]
			var err error
			rejection, err = call.admit(d, sequence, visible[call.Name] || disclosed[call.Name])
			if err != nil {
				return "", err
			}
		}
	}
	return rejection, nil
}

func (p *proposedCall) admit(d *definition, sequence uint64, disclosed bool) (string, error) {
	if delegate, ok := d.delegate(p.Name); ok {
		spec, err := delegate.childSpec(sequence, *p.ToolCall)
		if err != nil {
			return rejectedBatch(invalidArguments(p.Name, err.Error())), nil
		}
		p.child = &spec
		return "", nil
	}
	entry, found := d.tools.entries[p.Name]
	if !found || entry.deferred() && !disclosed {
		return rejectedBatch(d.tools.unavailable(p.Name)), nil
	}
	invocation, err := entry.prepare(*p.ToolCall, tool.Admission{})
	if err != nil {
		rejection, public := tool.ClassifyInputRejection(err)
		if !public {
			return "", errToolInputValidatorDefect
		}
		return rejectedBatch(invalidArguments(p.Name, rejection.Message())), nil
	}
	p.invocation = invocation
	return "", nil
}
