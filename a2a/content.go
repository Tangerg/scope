package a2a

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	sdka2a "github.com/a2aproject/a2a-go/v2/a2a"

	"github.com/Tangerg/scope/core/media"
	toolcontract "github.com/Tangerg/scope/core/tool"
)

const (
	MediaTypePlainText = "text/plain"
	MediaTypeJSON      = "application/json"
)

type textProjection struct{}

// requireTextExchange admits a remote card whose every skill can exchange plain
// text, the only mode this projection speaks; its other modes stay unused.
func (t textProjection) requireTextExchange(card *sdka2a.AgentCard) error {
	if len(card.Skills) == 0 {
		if err := t.requireTextMode(card.DefaultInputModes, card.DefaultOutputModes); err != nil {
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
		if err := t.requireTextMode(input, output); err != nil {
			return fmt.Errorf("%w %q: skill %q: %w", ErrInvalidCard, card.Name, skill.ID, err)
		}
	}
	return nil
}

func (t textProjection) requireTextMode(groups ...[]string) error {
	for _, modes := range groups {
		if len(modes) != 0 && !slices.ContainsFunc(modes, t.supportsMediaType) {
			return fmt.Errorf("%w: declared modes %q exclude plain text", ErrUnsupportedContent, modes)
		}
	}
	return nil
}

func (t textProjection) validateCard(card *sdka2a.AgentCard) error {
	if err := t.validateModes(card.DefaultInputModes, card.DefaultOutputModes); err != nil {
		return fmt.Errorf("%w %q: default modes: %w", ErrInvalidCard, card.Name, err)
	}
	for _, skill := range card.Skills {
		if err := t.validateModes(skill.InputModes, skill.OutputModes); err != nil {
			return fmt.Errorf("%w %q: skill %q: %w", ErrInvalidCard, card.Name, skill.ID, err)
		}
	}
	return nil
}

func (t textProjection) validateModes(groups ...[]string) error {
	for _, modes := range groups {
		for _, mode := range modes {
			if !t.supportsMediaType(mode) {
				return fmt.Errorf("%w: mode %q cannot be projected as plain text", ErrUnsupportedContent, mode)
			}
		}
	}
	return nil
}

func (textProjection) supportsMediaType(value string) bool {
	mediaType, err := media.ParseType(value)
	return err == nil && mediaType == MediaTypePlainText
}

func (textProjection) userMessage(text string) *sdka2a.Message {
	return sdka2a.NewMessage(sdka2a.MessageRoleUser, sdka2a.NewTextPart(text))
}

func requireAgentMessage(message *sdka2a.Message) error {
	if message == nil || message.Role != sdka2a.MessageRoleAgent {
		return fmt.Errorf("%w: expected a message from the remote agent", ErrInvalidResult)
	}
	return nil
}

func (t textProjection) agentText(message *sdka2a.Message) (string, error) {
	if err := requireAgentMessage(message); err != nil {
		return "", err
	}
	return t.parts(message.Parts)
}

// The text adapter accepts only plain text. A URL is not the referenced file,
// and a display marker cannot stand in for a binary artifact.
func (t textProjection) parts(parts sdka2a.ContentParts) (string, error) {
	var out strings.Builder
	for index, part := range parts {
		if part == nil {
			return "", fmt.Errorf("%w: nil part %d", ErrInvalidResult, index)
		}
		text, ok := part.Content.(sdka2a.Text)
		if !ok || part.Filename != "" || len(part.Metadata) > 0 || (part.MediaType != "" && !t.supportsMediaType(part.MediaType)) {
			return "", fmt.Errorf("%w at part %d (%T)", ErrUnsupportedContent, index, part.Content)
		}
		out.WriteString(string(text))
	}
	return out.String(), nil
}

// Successful tasks prefer artifacts over their status message. A task that ended
// unsuccessfully is a definite tool.Failure; any other unfinished state may
// still advance at the remote agent and stays an ordinary RemoteAgentError.
func (t textProjection) result(result sdka2a.SendMessageResult) (string, error) {
	switch r := result.(type) {
	case *sdka2a.Message:
		return t.agentText(r)
	case *sdka2a.Task:
		if r == nil {
			return "", fmt.Errorf("%w: nil task", ErrInvalidResult)
		}
		switch r.Status.State {
		case sdka2a.TaskStateCompleted:
			return t.task(r)
		case sdka2a.TaskStateFailed, sdka2a.TaskStateCanceled, sdka2a.TaskStateRejected:
			return "", t.failure(r)
		default:
			detail, err := t.status(r)
			return "", errors.Join(&RemoteAgentError{State: r.Status.State, Detail: detail}, err)
		}
	default:
		return "", fmt.Errorf("%w: unexpected %T", ErrInvalidResult, result)
	}
}

// failure keeps the artifacts the task published before it ended, because the
// model can act on partial work only if it sees it.
func (t textProjection) failure(task *sdka2a.Task) error {
	detail, detailErr := t.status(task)
	cause := &RemoteAgentError{State: task.Status.State, Detail: detail}
	text := cause.Error()
	artifacts, artifactErr := t.artifacts(task)
	if artifacts != "" {
		text += "\n\nOutput published before the task ended:\n" + artifacts
	}
	if detailErr != nil || artifactErr != nil {
		text += "\nThe task returned content that the text adapter cannot represent."
	}
	failure, err := toolcontract.NewFailure(toolcontract.FailureConfig{
		Kind: toolcontract.FailureKindFailed, Cause: errors.Join(cause, detailErr, artifactErr), Output: toolcontract.NewTextOutput(text),
	})
	if err != nil {
		return errors.Join(cause, err)
	}
	return failure
}

func (t textProjection) task(task *sdka2a.Task) (string, error) {
	if len(task.Artifacts) > 0 {
		text, err := t.artifacts(task)
		if err != nil {
			return "", err
		}
		return text, nil
	}
	return t.status(task)
}

func (t textProjection) artifacts(task *sdka2a.Task) (string, error) {
	var b strings.Builder
	var problems []error
	for index, a := range task.Artifacts {
		if a == nil {
			problems = append(problems, fmt.Errorf("%w: nil artifact %d", ErrInvalidResult, index))
			continue
		}
		text, err := t.parts(a.Parts)
		if err != nil {
			problems = append(problems, fmt.Errorf("artifact %d: %w", index, err))
			continue
		}
		b.WriteString(text)
	}
	return b.String(), errors.Join(problems...)
}

func (t textProjection) status(task *sdka2a.Task) (string, error) {
	if task.Status.Message == nil {
		return "", nil
	}
	return t.agentText(task.Status.Message)
}
