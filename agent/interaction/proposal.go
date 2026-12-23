package interaction

import (
	"context"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

type proposal []proposedCall

type proposedCall struct {
	*chat.ToolCall
	invocation tool.Invocation
	child      *run.ChildSpec
	disclosed  bool
}

func rejectedBatch(reason string) string { return reason + "; no call in this batch ran" }

func (p proposal) admit(ctx context.Context, d *definition, sequence uint64) (string, error) {
	for index := range p {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if rejection, err := p[index].admit(d, sequence); err != nil || rejection != "" {
			return rejection, err
		}
	}
	return "", nil
}

func (p proposal) rejected(reason string) chat.Message {
	refusal := rejectedCallResult(reason)
	results := make([]chat.ToolResult, len(p))
	for index, call := range p {
		results[index] = refusal.toolResult(*call.ToolCall)
	}
	return chat.NewToolMessage(results...)
}

func (p *proposedCall) admit(d *definition, sequence uint64) (string, error) {
	if delegate, ok := d.delegate(p.Name); ok {
		spec, err := delegate.childSpec(sequence, *p.ToolCall)
		if err != nil {
			return rejectedBatch(invalidArguments(p.Name, err.Error())), nil
		}
		p.child = &spec
		return "", nil
	}
	entry, available := d.tools.available(p.Name, p.disclosed)
	if !available {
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
