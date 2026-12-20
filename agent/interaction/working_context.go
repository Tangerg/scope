package interaction

import (
	"fmt"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/chat"
)

// Only Input is durable. A replacement derives its own visibility from the
// retained messages, so dropping an exchange also drops its disclosures.
type workingContext struct {
	Input
	visible toolNames
}

func (w *workingContext) admit(tools toolManifest) error {
	if err := w.Validate(); err != nil {
		return err
	}
	return w.indexTools(tools)
}

// An external transcript must prove that a reachable call produced each
// disclosure. A stored search result cannot advertise itself.
func (w *workingContext) indexTools(tools toolManifest) error {
	var visible toolNames
	pending := make(map[string]string)
	for _, message := range w.Messages {
		if message.Role != chat.RoleTool {
			clear(pending)
		}
		for index := range message.Parts {
			part := &message.Parts[index]
			switch part.Kind {
			case chat.PartDiscovery:
				if err := tools.discloseHosted(part.Discovery, &visible); err != nil {
					return err
				}
			case chat.PartToolCall:
				call := part.ToolCall
				if entry, available := tools.available(call.Name, visible[call.Name]); available && entry.project != nil {
					pending[call.ID] = call.Name
				}
			case chat.PartToolResult:
				result := part.ToolResult
				paired := pending[result.ID] == result.Name
				if result.Discovery != nil && !paired {
					return fmt.Errorf("%w: unpaired disclosure from tool %q", ErrInvalidProtocol, result.Name)
				}
				if paired && !result.IsError {
					if err := tools.validateProjection(result.Name, result.Output, result.Discovery, ""); err != nil {
						return err
					}
					if result.Discovery != nil {
						visible.add(result.Discovery.Loaded)
					}
				}
				delete(pending, result.ID)
			}
		}
	}
	w.visible = visible
	return nil
}

// Appended messages have already passed proposal, result or steering
// admission. A Step never calls a projector again for an admitted result.
func (w *workingContext) append(messages ...chat.Message) {
	for _, message := range messages {
		for index := range message.Parts {
			part := &message.Parts[index]
			switch part.Kind {
			case chat.PartDiscovery:
				w.visible.add(part.Discovery.Loaded)
			case chat.PartToolResult:
				if discovery := part.ToolResult.Discovery; discovery != nil {
					w.visible.add(discovery.Loaded)
				}
			}
		}
	}
	w.Messages = append(w.Messages, messages...)
}

func (w workingContext) replace(tools toolManifest, messages []chat.Message) (workingContext, error) {
	if err := chat.ValidateContextReplacement(w.Messages, messages, tools.discovery != nil); err != nil {
		return workingContext{}, err
	}
	current := workingContext{Input: Input{Messages: messages, Options: w.Options}}
	if err := current.indexTools(tools); err != nil {
		return workingContext{}, err
	}
	return current, nil
}

func (w workingContext) offer(d *definition, sequence uint64, applied []run.SignalID) modelRequest {
	return modelRequest{
		ModelCallSequence:     sequence,
		Request:               w,
		Tools:                 d.modelDefinitions(w.visible),
		Discovery:             d.tools.discovery,
		AppliedSteerSignalIDs: applied,
	}
}
