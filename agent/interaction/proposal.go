package interaction

import (
	"context"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/tool"
)

type proposal []proposedCall

func newProposal(sequence uint64, response *chat.Message) proposal {
	intents := toolCallIntents(sequence, response)
	if len(intents) == 0 {
		return nil
	}
	proposed := make(proposal, 0, len(intents))
	var loaded []string
	for index := range response.Parts {
		part := &response.Parts[index]
		if part.Kind == chat.PartToolCall {
			proposed = append(proposed, proposedCall{ToolCallIntent: intents[len(proposed)], loadedBefore: loaded})
		}
		loaded = append(loaded, loadedTools(part)...)
	}
	return proposed
}

type proposedCall struct {
	ToolCallIntent
	loadedBefore []string
	child        *run.ChildSpec
	concurrent   bool
	resource     string
}

func rejectedBatch(reason string) string { return reason + "; no call in this batch ran" }

func (p proposal) admit(ctx context.Context, tools toolManifest, messages []chat.Message) (string, error) {
	disclosed := tools.disclosed(messages)
	for index := range p {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if rejection, err := p[index].admit(tools, disclosed); err != nil || rejection != "" {
			return rejection, err
		}
	}
	return "", nil
}

func (p proposal) rejected(reason string) chat.Message {
	refusal := rejectedCallResult(reason)
	results := make([]chat.ToolResult, len(p))
	for index, call := range p {
		results[index] = refusal.toolResult(call.Call)
	}
	return chat.NewToolMessage(results...)
}

func (p *proposedCall) admit(tools toolManifest, disclosed toolNames) (string, error) {
	name := p.Call.Name
	entry, available := tools.available(name, disclosed[name] || slices.Contains(p.loadedBefore, name))
	if !available {
		return rejectedBatch(tools.unavailable(name)), nil
	}
	if entry.delegate.Valid() {
		spec, err := entry.delegate.childSpec(p.ModelCallSequence, p.Call)
		if err != nil {
			return rejectedBatch(invalidArguments(name, err.Error())), nil
		}
		p.child, p.concurrent = &spec, true
		return "", nil
	}
	invocation, err := entry.prepare(p.Call, tool.Admission{})
	if err != nil {
		rejection, public := tool.ClassifyInputRejection(err)
		if !public {
			return "", errToolInputValidatorDefect
		}
		return rejectedBatch(invalidArguments(name, rejection.Message())), nil
	}
	p.resource, p.concurrent, err = entry.classify(invocation)
	if err != nil {
		return "", fmt.Errorf("interaction: tool call %q concurrency: %w", p.Call.ID, err)
	}
	return "", nil
}

func (p proposedCall) start(tools toolManifest) (run.Effect, error) {
	if p.child != nil {
		return run.NewChildStartEffect(*p.child)
	}
	return toolDispatch{ToolCallIntent: p.ToolCallIntent}.effect(tools)
}

func (p proposedCall) resume(tools toolManifest, original run.EffectID, answered toolResume) (run.Effect, error) {
	p.ContinuationOf = original
	return toolDispatch{ToolCallIntent: p.ToolCallIntent, Resume: &answered}.effect(tools)
}
