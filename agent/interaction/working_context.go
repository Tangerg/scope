package interaction

import "github.com/Tangerg/scope/core/chat"

// Only Input is durable. A replacement derives its own visibility from the
// retained messages, so dropping an exchange also drops its disclosures.
type workingContext struct {
	Input
	visible toolNames
}

func (w *workingContext) admit(d *definition) error {
	if err := d.output.admit(w.Input); err != nil {
		return err
	}
	if err := w.Validate(); err != nil {
		return err
	}
	return w.indexTools(d.tools)
}

func (w *workingContext) indexTools(tools toolManifest) error {
	visible, err := tools.visibility(w.Messages)
	if err != nil {
		return err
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
