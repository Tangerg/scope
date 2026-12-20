package main

import (
	"context"
	jsonv2 "encoding/json/v2"
	"fmt"

	corecontent "github.com/Tangerg/scope/core/content"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/core/chat"
	toolcontract "github.com/Tangerg/scope/core/tool"
)

const (
	minimumDuplicateBytes   = 1024
	unchangedContextPolicy  = "unchanged"
	duplicateOutputPolicyID = "duplicate_tool_output"
)

type contextPolicy struct {
	ID      string
	Reducer interaction.ContextPreparer
}

type duplicateOutputReference struct {
	ToolCallID string `json:"identical_output_of_tool_call"`
}

// This policy keeps every call/result pair and every distinct output. It only
// factors repeated successful, unannotated plain text into backward references;
// it neither summarizes evidence nor treats an output as permission to act.
type duplicateToolOutputReducer struct{}

// everyModelCall prepares before each model call: the reduction is cheap, and
// a recorded preparation per call is what the evaluation compares.
func everyModelCall(uint64, *chat.Request) bool { return true }

func (duplicateToolOutputReducer) PreparationTrigger() func(uint64, *chat.Request) bool {
	return everyModelCall
}

func (duplicateToolOutputReducer) PrepareContext(ctx context.Context, invocation interaction.ContextInvocation) (interaction.PreparedContext, error) {
	if err := ctx.Err(); err != nil {
		return interaction.PreparedContext{}, err
	}
	request := invocation.Request()
	if request == nil {
		return interaction.PreparedContext{}, chat.ErrInvalidRequest
	}
	return reduceDuplicateOutputs(request)
}

// The invocation supplies a private snapshot. Publish a replacement only
// when at least one duplicate was actually shortened.
func reduceDuplicateOutputs(request *chat.Request) (interaction.PreparedContext, error) {
	var changes interaction.PreparedContext
	resultCounts := countToolResults(request.Messages)
	type outputKey struct{ name, text string }
	first := make(map[outputKey]string)
	for result, err := range request.ReducibleToolResults() {
		if err != nil {
			return interaction.PreparedContext{}, err
		}
		text, eligible := duplicateCandidate(result, resultCounts)
		if !eligible {
			continue
		}
		key := outputKey{result.Name, text}
		earlier, exists := first[key]
		if !exists {
			first[key] = result.ID
			continue
		}
		changed, err := referenceEarlierOutput(result, earlier)
		if err != nil {
			return interaction.PreparedContext{}, err
		}
		if changed {
			changes.Messages = request.Messages
		}
	}
	return changes, nil
}

func countToolResults(messages []chat.Message) map[string]int {
	counts := make(map[string]int)
	for _, message := range messages {
		for _, part := range message.Parts {
			if part.Kind == chat.PartToolResult {
				counts[part.ToolResult.ID]++
			}
		}
	}
	return counts
}

// duplicateCandidate admits only a uniquely identified, successful,
// unannotated plain-text output large enough to be worth a reference.
func duplicateCandidate(result *chat.ToolResult, resultCounts map[string]int) (string, bool) {
	if result.IsError || resultCounts[result.ID] != 1 || len(result.Output.Details) != 0 || len(result.Output.Content) != 1 {
		return "", false
	}
	block := result.Output.Content[0]
	if block.Kind != corecontent.Text || len(block.Citations) != 0 || block.Metadata.Len() != 0 || len(block.Text) < minimumDuplicateBytes {
		return "", false
	}
	return block.Text, true
}

// referenceEarlierOutput replaces result's output with a reference to the
// earlier identical one only when the reference is smaller.
func referenceEarlierOutput(result *chat.ToolResult, earlier string) (bool, error) {
	reference, err := jsonv2.Marshal(duplicateOutputReference{ToolCallID: earlier})
	if err != nil {
		return false, fmt.Errorf("encode duplicate output reference: %w", err)
	}
	// References stay below the eligibility floor. They cannot become
	// another full-output candidate on later calls or after restoration.
	if len(reference) >= minimumDuplicateBytes {
		return false, nil
	}
	replacement := toolcontract.NewTextOutput(string(reference))
	originalBytes, err := jsonv2.Marshal(result.Output)
	if err != nil {
		return false, fmt.Errorf("measure original Tool output: %w", err)
	}
	replacementBytes, err := jsonv2.Marshal(replacement)
	if err != nil {
		return false, fmt.Errorf("measure replacement Tool output: %w", err)
	}
	if len(replacementBytes) < len(originalBytes) {
		result.Output = replacement
		return true, nil
	}
	return false, nil
}

var _ interaction.ContextPreparer = duplicateToolOutputReducer{}
