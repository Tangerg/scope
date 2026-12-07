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

func (id TurnID) Validate() error {
	if err := validateIdentifier(string(id)); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidTurnID, err)
	}
	return nil
}

// TurnRequest is the immutable host intent. Binding and RunRef identify the
// exact managed program and its durable run, respectively.
type TurnRequest struct {
	Conversation ConversationID `json:"conversation"`
	ID           TurnID         `json:"turn_id"`
	Binding      string         `json:"binding"`
	RunRef       string         `json:"run_ref"`
	System       []chat.Message `json:"system,omitempty"`
	User         chat.Message   `json:"user"`
	Options      chat.Options   `json:"options,omitzero"`
}

func (t TurnRequest) Validate() error {
	if err := t.Conversation.Validate(); err != nil {
		return err
	}
	if err := t.ID.Validate(); err != nil {
		return err
	}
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

func (t TurnRequest) cloneIntent() TurnRequest {
	t.System = historyMessages(t.System).clone()
	t.User = t.User.Clone()
	t.Options = t.Options.Clone()
	return t
}

// Turn freezes the admitted intent and selected history before any run effects.
// CompletionDigest is projected from the store's atomic completion record.
type Turn struct {
	TurnRequest
	History          []chat.Message `json:"history,omitempty"`
	CompletionDigest string         `json:"-"`
}

func AcceptTurn(request TurnRequest, view ContextView) (Turn, error) {
	turn := Turn{TurnRequest: request.cloneIntent(), History: view.Prompt()}
	if err := turn.Validate(); err != nil {
		return Turn{}, err
	}
	return turn, nil
}

func (t Turn) Validate() error {
	if err := t.TurnRequest.Validate(); err != nil {
		return err
	}
	if err := historyMessages(t.History).rejectSystemMessages(); err != nil {
		return err
	}
	for index, message := range t.History {
		if err := message.Validate(); err != nil {
			return fmt.Errorf("%w: history[%d]: %w", chat.ErrInvalidRequest, index, err)
		}
	}
	return nil
}

// Input projects an independent model request from the frozen acceptance.
func (t Turn) Input() *chat.Request {
	messages := make([]chat.Message, 0, len(t.System)+len(t.History)+1)
	for _, prefix := range [][]chat.Message{t.System, t.History} {
		for _, message := range prefix {
			messages = append(messages, message.Clone())
		}
	}
	return &chat.Request{Messages: append(messages, t.User.Clone()), Options: t.Options.Clone()}
}

func (t Turn) Matches(request TurnRequest) error {
	if err := request.Validate(); err != nil {
		return err
	}
	want, err := canonicalWire(request)
	if err != nil {
		return err
	}
	got, err := canonicalWire(t.TurnRequest)
	if err != nil {
		return err
	}
	if !bytes.Equal(got, want) {
		return ErrTurnConflict
	}
	return nil
}

func (t Turn) Clone() Turn {
	t.TurnRequest = t.cloneIntent()
	t.History = historyMessages(t.History).clone()
	return t
}

// TurnCompletion projects the replayable part of a terminal run. Messages only
// contains completed assistant and tool exchanges after the admitted user input.
type TurnCompletion struct {
	Conversation ConversationID
	ID           TurnID
	RunRef       string
	Messages     []chat.Message
}

// BatchFor freezes the complete transcript behind this turn, including its
// admitted user input. Stores compare the same digest on every retry.
func (t TurnCompletion) BatchFor(turn Turn) (Batch, error) {
	if t.Conversation != turn.Conversation || t.ID != turn.ID || t.RunRef != turn.RunRef {
		return Batch{}, ErrTurnConflict
	}
	if err := t.Validate(); err != nil {
		return Batch{}, err
	}
	return NewBatch(turn.Conversation, AppendID(turn.ID), append([]chat.Message{turn.User}, t.Messages...)...)
}

func (t TurnCompletion) Validate() error {
	if err := t.Conversation.Validate(); err != nil {
		return err
	}
	if err := t.ID.Validate(); err != nil {
		return err
	}
	if err := validateIdentifier(t.RunRef); err != nil {
		return err
	}
	var pending []chat.ToolCall
	for _, message := range t.Messages {
		if err := message.Validate(); err != nil {
			return err
		}
		if len(pending) == 0 && message.Role == chat.RoleAssistant {
			pending = message.ToolCalls()
			continue
		}
		if message.Role != chat.RoleTool || len(message.Parts) != len(pending) {
			return fmt.Errorf("session: turn completion requires complete assistant and tool exchanges")
		}
		for index, part := range message.Parts {
			call := pending[index]
			if part.ToolResult.ID != call.ID || part.ToolResult.Name != call.Name {
				return fmt.Errorf("session: turn completion has an unpaired tool result")
			}
		}
		pending = nil
	}
	if len(pending) != 0 {
		return fmt.Errorf("session: turn completion has unfinished tool calls")
	}
	return nil
}

type TurnStore interface {
	// BeginTurn admits exactly one active turn, or returns the prior acceptance
	// for the same intent. Context selection and admission share one boundary.
	BeginTurn(context.Context, TurnRequest) (Turn, error)
	LoadTurn(context.Context, ConversationID, TurnID) (Turn, error)
	// CompleteTurn records the terminal projection and releases the active slot
	// atomically. Repeating an identical completion is safe.
	CompleteTurn(context.Context, TurnCompletion) error
}
