package chat

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"slices"

	"github.com/Tangerg/scope/core/tool"
)

var ErrContextReplay = errors.New("chat: invalid context replay")

// ValidateContextReplacement protects replay records from text reduction. A
// replacement may discard complete ordinary tool exchanges. Retained native
// controls and their original order must survive the replacement.
func ValidateContextReplacement(original, replacement []Message, nativeDiscovery bool) error {
	prior, err := contextReplayParts(original, nativeDiscovery)
	if err != nil {
		return err
	}
	next, err := contextReplayParts(replacement, nativeDiscovery)
	if err != nil {
		return err
	}
	position := 0
	for _, part := range prior {
		if position < len(next) && part == next[position] {
			position++
		} else if part.native {
			return fmt.Errorf("%w: replacement removed or changed a native replay part", ErrContextReplay)
		}
	}
	if position != len(next) {
		return fmt.Errorf("%w: replacement introduced or reordered a tool exchange", ErrContextReplay)
	}
	return nil
}

type replayPart struct {
	wire   string
	native bool
}

type pendingReplayCall struct {
	name   string
	native bool
}

func contextReplayParts(messages []Message, nativeDiscovery bool) ([]replayPart, error) {
	var parts []replayPart
	pending := make(map[string]pendingReplayCall)
	for index, message := range messages {
		if message.Role != RoleTool && len(pending) != 0 {
			return nil, fmt.Errorf("%w: unfinished tool exchange at messages[%d]", ErrContextReplay, index)
		}
		protectCalls := slices.ContainsFunc(message.Parts, func(part Part) bool {
			return part.Kind == PartDiscovery || part.Kind == PartReasoning && len(part.ReasoningState) != 0
		})
		for _, part := range message.Parts {
			native := false
			switch part.Kind {
			case PartToolCall:
				if part.ToolCall == nil {
					return nil, ErrContextReplay
				}
				call := part.ToolCall
				if _, exists := pending[call.ID]; exists {
					return nil, fmt.Errorf("%w: ambiguous tool call %q", ErrContextReplay, call.ID)
				}
				native = protectCalls || nativeDiscovery && call.Name == ToolSearchName
				pending[call.ID] = pendingReplayCall{name: call.Name, native: native}
			case PartToolResult:
				if part.ToolResult == nil {
					return nil, ErrContextReplay
				}
				result := part.ToolResult
				call, exists := pending[result.ID]
				if !exists || call.name != result.Name {
					return nil, fmt.Errorf("%w: unpaired tool result %q", ErrContextReplay, result.ID)
				}
				delete(pending, result.ID)
				native = call.native || nativeDiscovery && result.Discovery != nil
				if !native {
					// Output reduction still preserves the settled call identity,
					// success or failure, and any local disclosure.
					rendered := *result
					rendered.Output = tool.Output{}
					part.ToolResult = &rendered
				}
			case PartDiscovery:
				native = true
			case PartReasoning:
				native = len(part.ReasoningState) != 0
				if !native {
					continue
				}
			default:
				continue
			}
			wire, err := jsonv2.Marshal(part, jsonv2.Deterministic(true))
			if err != nil {
				return nil, fmt.Errorf("%w: %w", ErrContextReplay, err)
			}
			parts = append(parts, replayPart{wire: string(wire), native: native})
		}
	}
	if len(pending) != 0 {
		return nil, fmt.Errorf("%w: unfinished tool calls", ErrContextReplay)
	}
	return parts, nil
}
