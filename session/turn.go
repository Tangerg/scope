package session

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"fmt"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/jsonschema/jsoncodec"
)

var (
	ErrInvalidTurnIntent = errors.New("session: invalid turn intent")
	ErrInvalidTurnID     = errors.New("session: invalid turn ID")
	ErrTurnInProgress    = errors.New("session: another turn is in progress")
	ErrTurnConflict      = errors.New("session: turn identity names a different intent or result")
	ErrTurnNotFound      = errors.New("session: turn not found")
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

// TurnConfig supplies the program, durable run and model input for a turn.
type TurnConfig struct {
	Binding string         `json:"binding"`
	RunRef  string         `json:"run_ref"`
	System  []chat.Message `json:"system,omitempty"`
	User    chat.Message   `json:"user"`
	Options chat.Options   `json:"options,omitzero"`
}

func (t TurnConfig) clone() TurnConfig {
	t.System = historyMessages(t.System).clone()
	t.User = t.User.Clone()
	t.Options = t.Options.Clone()
	return t
}

func (t TurnConfig) validateShape() error {
	for _, value := range []string{t.Binding, t.RunRef} {
		if err := validateIdentifier(value); err != nil {
			return fmt.Errorf("%w: identity: %w", ErrInvalidTurnIntent, err)
		}
	}
	if t.User.Role != chat.RoleUser {
		return fmt.Errorf("%w: one user message required", ErrInvalidTurnIntent)
	}
	for i := range t.System {
		if t.System[i].Role != chat.RoleSystem {
			return fmt.Errorf("%w: system[%d] requires a system message", ErrInvalidTurnIntent, i)
		}
	}
	return nil
}

// TurnIntent shares one immutable admission across retries and projections.
// Its zero value is invalid. Use Matches for independently admitted inputs.
type TurnIntent struct {
	config *TurnConfig
}

func NewTurnIntent(config TurnConfig) (TurnIntent, error) {
	if err := config.validateShape(); err != nil {
		return TurnIntent{}, err
	}
	for i := range config.System {
		if err := config.System[i].Validate(); err != nil {
			return TurnIntent{}, fmt.Errorf("%w: system[%d]: %w", ErrInvalidTurnIntent, i, err)
		}
	}
	if err := config.User.Validate(); err != nil {
		return TurnIntent{}, fmt.Errorf("%w: user: %w", ErrInvalidTurnIntent, err)
	}
	if err := config.Options.Validate(); err != nil {
		return TurnIntent{}, fmt.Errorf("%w: options: %w", ErrInvalidTurnIntent, err)
	}
	return TurnIntent{config: new(config.clone())}, nil
}

func (t TurnIntent) Validate() error {
	if t.config == nil {
		return ErrInvalidTurnIntent
	}
	return nil
}

func (t TurnIntent) value() TurnConfig {
	if t.config == nil {
		return TurnConfig{}
	}
	return *t.config
}

func (t TurnIntent) Binding() string { return t.value().Binding }
func (t TurnIntent) RunRef() string  { return t.value().RunRef }

// Config returns an independent copy of the admitted input.
func (t TurnIntent) Config() TurnConfig { return t.value().clone() }

func (t TurnIntent) MarshalJSONTo(encoder *jsontext.Encoder) error {
	if err := t.Validate(); err != nil {
		return err
	}
	return jsoncodec.Encode(encoder, t.config)
}

func (t *TurnIntent) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	config, err := jsoncodec.Decode[*TurnConfig](decoder)
	if err != nil {
		return fmt.Errorf("%w: decode: %w", ErrInvalidTurnIntent, err)
	}
	if config == nil {
		return ErrInvalidTurnIntent
	}
	// The message and option codecs already admitted their own contents.
	if err := config.validateShape(); err != nil {
		return err
	}
	t.config = config
	return nil
}

func (TurnIntent) JSONSchemaModel() any { return TurnConfig{} }

// Matches compares admitted inputs using the same rules as append retries.
func (t TurnIntent) Matches(other TurnIntent) error {
	if t.config == nil || other.config == nil {
		return ErrInvalidTurnIntent
	}
	if t.config == other.config {
		return nil
	}
	want, err := canonicalWire(other.config)
	if err != nil {
		return err
	}
	got, err := canonicalWire(t.config)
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
	turn := Turn{Intent: intent, History: historyMessages(view.Prompt()).clone()}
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
	intent := t.Intent.value()
	messages := make([]chat.Message, 0, len(intent.System)+len(t.History)+1)
	for _, prefix := range [][]chat.Message{intent.System, t.History} {
		for _, message := range prefix {
			messages = append(messages, message.Clone())
		}
	}
	return &chat.Request{Messages: append(messages, intent.User.Clone()), Options: intent.Options.Clone()}
}

func (t Turn) Clone() Turn {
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
	if err := intent.Validate(); err != nil {
		return Transcript{}, err
	}
	if t.RunRef != intent.RunRef() {
		return Transcript{}, ErrTurnConflict
	}
	if err := t.validateRoles(); err != nil {
		return Transcript{}, err
	}
	messages := make([]chat.Message, 1, 1+len(t.Messages))
	messages[0] = intent.config.User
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
