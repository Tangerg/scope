package session

import (
	"bytes"
	"context"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
)

var (
	ErrInvalidTurnID  = errors.New("session: invalid turn ID")
	ErrTurnInProgress = errors.New("session: another turn is in progress")
	ErrTurnConflict   = errors.New("session: turn identity names a different intent or result")
	ErrTurnNotFound   = errors.New("session: turn not found")
)

type TurnID string

func (t TurnID) Validate() error {
	if err := validateIdentifier(string(t)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidTurnID, err)
	}
	return nil
}

// TurnKey identifies an admission within a conversation. Its namespace is
// independent of direct append IDs.
type TurnKey struct {
	Conversation ConversationID
	ID           TurnID
}

func (t TurnKey) Validate() error {
	if err := t.Conversation.Validate(); err != nil {
		return err
	}
	return t.ID.Validate()
}

// TurnIntent is the input supplied at admission. Binding and RunRef identify
// the exact managed program and its durable run.
type TurnIntent struct {
	Binding string         `json:"binding"`
	RunRef  string         `json:"run_ref"`
	System  []chat.Message `json:"system,omitempty"`
	User    chat.Message   `json:"user"`
	Options chat.Options   `json:"options,omitzero"`
}

func (t TurnIntent) Validate() error {
	for _, value := range []string{t.Binding, t.RunRef} {
		if err := validateIdentifier(value); err != nil {
			return fmt.Errorf("session: invalid turn identity: %w", err)
		}
	}
	if t.User.Role != chat.RoleUser {
		return fmt.Errorf("session: turn must supply one user message")
	}
	for _, message := range t.System {
		if message.Role != chat.RoleSystem {
			return fmt.Errorf("session: turn system prefix requires system messages")
		}
		if err := message.Validate(); err != nil {
			return err
		}
	}
	if err := t.User.Validate(); err != nil {
		return err
	}
	return t.Options.Validate()
}

func (t TurnIntent) Clone() TurnIntent {
	t.System = historyMessages(t.System).clone()
	t.User = t.User.Clone()
	t.Options = t.Options.Clone()
	return t
}

// Matches compares two admitted intents using the same rules as append retries.
func (t TurnIntent) Matches(other TurnIntent) error {
	want, err := canonicalWire(other)
	if err != nil {
		return err
	}
	got, err := canonicalWire(t)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return ErrTurnConflict
	}
	return nil
}

// Turn freezes the admitted intent and selected history before any run effects.
// CompletionDigest is projected from the store's atomic completion record.
type Turn struct {
	Intent           TurnIntent     `json:"intent"`
	History          []chat.Message `json:"history,omitempty"`
	CompletionDigest string         `json:"-"`
}

func AcceptTurn(intent TurnIntent, view ContextView) (Turn, error) {
	if err := view.ValidateBoundary(); err != nil {
		return Turn{}, err
	}
	turn := Turn{Intent: intent.Clone(), History: historyMessages(view.Prompt()).clone()}
	if err := turn.Validate(); err != nil {
		return Turn{}, err
	}
	return turn, nil
}

func (t Turn) Validate() error {
	if err := t.Intent.Validate(); err != nil {
		return err
	}
	return historyMessages(t.History).validate()
}

// Input projects an independent model request from the frozen acceptance.
func (t Turn) Input() *chat.Request {
	messages := make([]chat.Message, 0, len(t.Intent.System)+len(t.History)+1)
	for _, prefix := range [][]chat.Message{t.Intent.System, t.History} {
		for _, message := range prefix {
			messages = append(messages, message.Clone())
		}
	}
	return &chat.Request{Messages: append(messages, t.Intent.User.Clone()), Options: t.Intent.Options.Clone()}
}

func (t Turn) Clone() Turn {
	t.Intent = t.Intent.Clone()
	t.History = historyMessages(t.History).clone()
	return t
}

// TurnCompletion projects a terminal run after the admitted user input. Only
// assistant and tool messages may appear, with every proposed call answered.
type TurnCompletion struct {
	RunRef   string
	Messages []chat.Message
}

// TranscriptFor binds the result to the user message admitted by the store.
// An empty result still commits that user message.
func (t TurnCompletion) TranscriptFor(intent TurnIntent) (Transcript, error) {
	if t.RunRef != intent.RunRef {
		return Transcript{}, ErrTurnConflict
	}
	if err := t.validateRoles(); err != nil {
		return Transcript{}, err
	}
	messages := make([]chat.Message, 1, 1+len(t.Messages))
	messages[0] = intent.User
	return freezeTranscript(append(messages, t.Messages...))
}

func (t TurnCompletion) Validate() error {
	if err := validateIdentifier(t.RunRef); err != nil {
		return err
	}
	if err := t.validateRoles(); err != nil {
		return err
	}
	return chat.ValidateTranscript(t.Messages)
}

func (t TurnCompletion) validateRoles() error {
	for i := range t.Messages {
		message := &t.Messages[i]
		if message.Role != chat.RoleAssistant && message.Role != chat.RoleTool {
			return fmt.Errorf("session: turn completion only accepts assistant and tool messages")
		}
	}
	return nil
}

type TurnStore interface {
	// BeginTurn admits exactly one active turn, or returns the prior acceptance
	// for the same intent. Context selection and admission share one boundary.
	BeginTurn(context.Context, TurnKey, TurnIntent) (Turn, error)
	LoadTurn(context.Context, TurnKey) (Turn, error)
	// CompleteTurn records the terminal projection and releases the active slot
	// atomically. Repeating an identical completion is safe.
	CompleteTurn(context.Context, TurnKey, TurnCompletion) error
}
