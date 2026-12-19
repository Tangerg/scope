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
// replacement may discard complete ordinary tool exchanges. Messages carrying
// opaque provider state must remain intact with their tool results because only
// the issuer knows how the native state relates to the surrounding parts.
func ValidateContextReplacement(original, replacement []Message, nativeDiscovery bool) error {
	prior, err := contextReplayRecords(original, nativeDiscovery)
	if err != nil {
		return err
	}
	next, err := contextReplayRecords(replacement, nativeDiscovery)
	if err != nil {
		return err
	}
	position := 0
	for _, part := range prior {
		if position < len(next) && part.matches(next[position]) {
			position++
		} else if part.native {
			return fmt.Errorf("%w: replacement removed or changed a native replay record", ErrContextReplay)
		}
	}
	if position != len(next) {
		return fmt.Errorf("%w: replacement introduced or reordered replay records", ErrContextReplay)
	}
	return nil
}

type replayRecord struct {
	wire   string
	native bool
	// A provider can reuse a call ID in another exchange. Result wire values
	// identify the name and ID; the paired proposals own their arguments.
	arguments []string
}

func (r replayRecord) matches(other replayRecord) bool {
	return r.native == other.native && r.wire == other.wire && slices.Equal(r.arguments, other.arguments)
}

type replayRecords []replayRecord

func (records *replayRecords) add(value any, native bool, arguments []string) error {
	wire, err := jsonv2.Marshal(value, jsonv2.Deterministic(true))
	if err != nil {
		return fmt.Errorf("%w: %w", ErrContextReplay, err)
	}
	*records = append(*records, replayRecord{wire: string(wire), native: native, arguments: arguments})
	return nil
}

type pendingReplayCall struct {
	proposal *ToolCall
	native   bool
}

func contextReplayRecords(messages []Message, nativeDiscovery bool) (replayRecords, error) {
	var records replayRecords
	pending := make(map[string]pendingReplayCall)
	for index, message := range messages {
		if message.Role != RoleTool && len(pending) != 0 {
			return nil, fmt.Errorf("%w: unfinished tool exchange at messages[%d]", ErrContextReplay, index)
		}
		nativeMessage := message.Metadata.Len() != 0 || slices.ContainsFunc(message.Parts, func(part Part) bool {
			return part.Metadata.Len() != 0 || len(part.ReasoningState) != 0 || part.Kind == PartDiscovery ||
				nativeDiscovery && part.ToolCall != nil && part.ToolCall.Name == ToolSearchName
		})
		var arguments []string
		for _, part := range message.Parts {
			native := nativeMessage
			switch part.Kind {
			case PartToolCall:
				if part.ToolCall == nil {
					return nil, ErrContextReplay
				}
				call := part.ToolCall
				if _, exists := pending[call.ID]; exists {
					return nil, fmt.Errorf("%w: ambiguous tool call %q", ErrContextReplay, call.ID)
				}
				pending[call.ID] = pendingReplayCall{proposal: call, native: native}
			case PartToolResult:
				if part.ToolResult == nil {
					return nil, ErrContextReplay
				}
				result := part.ToolResult
				call, exists := pending[result.ID]
				if !exists || call.proposal.Name != result.Name {
					return nil, fmt.Errorf("%w: unpaired tool result %q", ErrContextReplay, result.ID)
				}
				delete(pending, result.ID)
				arguments = append(arguments, call.proposal.Arguments)
				native = nativeMessage || call.native || nativeDiscovery && result.Discovery != nil
				if !native {
					// Output reduction still preserves the settled call identity,
					// success or failure, and any local disclosure.
					rendered := *result
					rendered.Output = tool.Output{}
					part.ToolResult = &rendered
				}
			default:
				continue
			}
			if !nativeMessage {
				if err := records.add(part, native, arguments); err != nil {
					return nil, err
				}
				arguments = nil
			}
		}
		if nativeMessage {
			if err := records.add(message, true, arguments); err != nil {
				return nil, err
			}
		}
	}
	if len(pending) != 0 {
		return nil, fmt.Errorf("%w: unfinished tool calls", ErrContextReplay)
	}
	return records, nil
}
