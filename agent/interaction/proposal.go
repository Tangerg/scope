package interaction

import (
	"context"
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

type proposal []proposedCall

type proposedCall struct {
	*chat.ToolCall
	disclosed  bool
	child      *run.ChildSpec
	concurrent bool
	resource   string
}

func rejectedBatch(reason string) string { return reason + "; no call in this batch ran" }

func (p proposal) admit(ctx context.Context, tools toolManifest, sequence uint64) (string, error) {
	for index := range p {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if rejection, err := p[index].admit(tools, sequence); err != nil || rejection != "" {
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

func (p *proposedCall) admit(tools toolManifest, sequence uint64) (string, error) {
	entry, available := tools.available(p.Name, p.disclosed)
	if !available {
		return rejectedBatch(tools.unavailable(p.Name)), nil
	}
	if entry.delegate.Valid() {
		spec, err := entry.delegate.childSpec(sequence, *p.ToolCall)
		if err != nil {
			return rejectedBatch(invalidArguments(p.Name, err.Error())), nil
		}
		p.child, p.concurrent = &spec, true
		return "", nil
	}
	invocation, err := entry.prepare(*p.ToolCall, tool.Admission{})
	if err != nil {
		rejection, public := tool.ClassifyInputRejection(err)
		if !public {
			return "", errToolInputValidatorDefect
		}
		return rejectedBatch(invalidArguments(p.Name, rejection.Message())), nil
	}
	p.resource, p.concurrent, err = entry.classify(invocation)
	if err != nil {
		return "", fmt.Errorf("interaction: tool call %q concurrency: %w", p.ID, err)
	}
	return "", nil
}

func (p proposedCall) effect(tools toolManifest) (run.Effect, error) {
	if p.child != nil {
		return run.NewChildStartEffect(*p.child)
	}
	return toolDispatch{Call: *p.ToolCall}.effect(tools)
}
