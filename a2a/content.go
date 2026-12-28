package a2a

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/Tangerg/scope/core/media"
	"github.com/Tangerg/scope/core/tool"
)

const (
	MediaTypePlainText = "text/plain"
	MediaTypeJSON      = "application/json"
)

func requireTextExchange(card *sdka2a.AgentCard) error {
	if len(card.Skills) == 0 {
		if err := requireTextMode(card.DefaultInputModes, card.DefaultOutputModes); err != nil {
			return fmt.Errorf("%w %q: default modes: %w", ErrInvalidCard, card.Name, err)
		}
	}
	for _, skill := range card.Skills {
		input, output := skill.InputModes, skill.OutputModes
		if len(input) == 0 {
			input = card.DefaultInputModes
		}
		if len(output) == 0 {
			output = card.DefaultOutputModes
		}
		if err := requireTextMode(input, output); err != nil {
			return fmt.Errorf("%w %q: skill %q: %w", ErrInvalidCard, card.Name, skill.ID, err)
		}
	}
	return nil
}

func requireTextMode(groups ...[]string) error {
	for _, modes := range groups {
		if len(modes) != 0 && !slices.ContainsFunc(modes, isPlainText) {
			return fmt.Errorf("%w: declared modes %q exclude plain text", ErrUnsupportedContent, modes)
		}
	}
	return nil
}

func validateCard(card *sdka2a.AgentCard) error {
	if err := validateModes(card.DefaultInputModes, card.DefaultOutputModes); err != nil {
		return fmt.Errorf("%w %q: default modes: %w", ErrInvalidCard, card.Name, err)
	}
	for _, skill := range card.Skills {
		if err := validateModes(skill.InputModes, skill.OutputModes); err != nil {
			return fmt.Errorf("%w %q: skill %q: %w", ErrInvalidCard, card.Name, skill.ID, err)
		}
	}
	return nil
}

func validateModes(groups ...[]string) error {
	for _, modes := range groups {
		for _, mode := range modes {
			if !isPlainText(mode) {
				return fmt.Errorf("%w: mode %q cannot be projected as plain text", ErrUnsupportedContent, mode)
			}
		}
	}
	return nil
}

func isPlainText(value string) bool {
	mediaType, err := media.ParseType(value)
	return err == nil && mediaType == MediaTypePlainText
}

func newUserMessage(text string) *sdka2a.Message {
	return sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart(text))
}

func requireAgentMessage(message *sdka2a.Message) error {
	if message == nil || message.Role != sdka2a.MessageRoleAgent {
		return fmt.Errorf("%w: expected a message from the remote agent", ErrInvalidResult)
	}
	return nil
}

func agentText(message *sdka2a.Message) (string, error) {
	if err := requireAgentMessage(message); err != nil {
		return "", err
	}
	return joinText(message.Parts)
}

func joinText(parts sdka2a.ContentParts) (string, error) {
	var out strings.Builder
	for index, part := range parts {
		if part == nil {
			return "", fmt.Errorf("%w: nil part %d", ErrInvalidResult, index)
		}
		text, ok := part.Content.(sdka2a.Text)
		if !ok || part.Filename != "" || len(part.Metadata) > 0 || (part.MediaType != "" && !isPlainText(part.MediaType)) {
			return "", fmt.Errorf("%w at part %d (%T)", ErrUnsupportedContent, index, part.Content)
		}
		out.WriteString(string(text))
	}
	return out.String(), nil
}

func resultText(result sdka2a.SendMessageResult) (string, error) {
	switch r := result.(type) {
	case *sdka2a.Message:
		return agentText(r)
	case *sdka2a.Task:
		if r == nil {
			return "", fmt.Errorf("%w: nil task", ErrInvalidResult)
		}
		switch r.Status.State {
		case sdka2a.TaskStateCompleted:
			return taskText(r)
		case sdka2a.TaskStateFailed, sdka2a.TaskStateCanceled, sdka2a.TaskStateRejected:
			return "", taskFailure(r)
		default:
			detail, err := statusText(r)
			return "", errors.Join(&RemoteAgentError{State: r.Status.State, Detail: detail}, err)
		}
	default:
		return "", fmt.Errorf("%w: unexpected %T", ErrInvalidResult, result)
	}
}

func taskFailure(task *sdka2a.Task) error {
	detail, detailErr := statusText(task)
	cause := &RemoteAgentError{State: task.Status.State, Detail: detail}
	text := cause.Error()
	artifacts, artifactErr := artifactText(task)
	if artifacts != "" {
		text += "\n\nOutput published before the task ended:\n" + artifacts
	}
	if detailErr != nil || artifactErr != nil {
		text += "\nThe task returned content that the text adapter cannot represent."
	}
	failure, err := tool.NewFailure(tool.FailureConfig{
		Kind: tool.FailureKindFailed, Cause: errors.Join(cause, detailErr, artifactErr), Output: tool.NewTextOutput(text),
	})
	if err != nil {
		return errors.Join(cause, err)
	}
	return failure
}

func taskText(task *sdka2a.Task) (string, error) {
	if len(task.Artifacts) > 0 {
		return artifactText(task)
	}
	return statusText(task)
}

func artifactText(task *sdka2a.Task) (string, error) {
	var b strings.Builder
	var problems []error
	for index, a := range task.Artifacts {
		if a == nil {
			problems = append(problems, fmt.Errorf("%w: nil artifact %d", ErrInvalidResult, index))
			continue
		}
		text, err := joinText(a.Parts)
		if err != nil {
			problems = append(problems, fmt.Errorf("artifact %d: %w", index, err))
			continue
		}
		b.WriteString(text)
	}
	return b.String(), errors.Join(problems...)
}

func statusText(task *sdka2a.Task) (string, error) {
	if task.Status.Message == nil {
		return "", nil
	}
	return agentText(task.Status.Message)
}
