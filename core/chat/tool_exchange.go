package chat

import "fmt"

// ValidateTranscript checks the shape of every message and requires complete
// tool exchanges. The pending calls already enforce unique IDs, including
// results split across messages. Standalone Message.Validate has no such index.
func ValidateTranscript(messages []Message) error {
	hasTools := false
	for i := range messages {
		if err := messages[i].validateParts(); err != nil {
			return fmt.Errorf("messages[%d]: %w", i, err)
		}
		toolParts, err := messages[i].validateRoles()
		if err != nil {
			return fmt.Errorf("messages[%d]: %w", i, err)
		}
		hasTools = hasTools || toolParts != 0
	}
	if !hasTools {
		return nil
	}
	return ValidateToolExchanges(messages)
}

// ValidateToolExchanges checks the relationships between individually valid
// messages. An assistant proposal must be answered before the next non-tool
// message. Results may arrive in separate messages and in any order.
func ValidateToolExchanges(messages []Message) error {
	pending := make(pendingCalls)
	for i := range messages {
		message := &messages[i]
		if err := pending.before(message.Role); err != nil {
			return fmt.Errorf("messages[%d]: %w", i, err)
		}
		for j := range message.Parts {
			part := &message.Parts[j]
			if !part.Kind.isToolPart() {
				continue
			}
			if err := pending.pair(message.Role, part); err != nil {
				return fmt.Errorf("messages[%d]: %w", i, err)
			}
		}
	}
	return pending.complete()
}

// A call ID is unique within its issuing exchange and reusable after settlement.
type pendingCalls map[string]string

func (p pendingCalls) before(role Role) error {
	if role == RoleTool {
		return nil
	}
	return p.complete()
}

func (p pendingCalls) pair(role Role, part *Part) error {
	if part.Kind == PartToolCall {
		call := part.ToolCall
		if call == nil || role != RoleAssistant {
			return ErrContextReplay
		}
		if _, exists := p[call.ID]; exists {
			return fmt.Errorf("%w: ambiguous tool call %q", ErrContextReplay, call.ID)
		}
		p[call.ID] = call.Name
		return nil
	}
	result := part.ToolResult
	if result == nil || role != RoleTool {
		return ErrContextReplay
	}
	if name, ok := p[result.ID]; !ok || name != result.Name {
		return fmt.Errorf("%w: unpaired tool result %q", ErrContextReplay, result.ID)
	}
	delete(p, result.ID)
	return nil
}

func (p pendingCalls) complete() error {
	if len(p) != 0 {
		return errUnansweredCalls
	}
	return nil
}

var errUnansweredCalls = fmt.Errorf("%w: unfinished tool exchange", ErrContextReplay)
