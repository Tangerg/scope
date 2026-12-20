package session_test

import (
	jsonv2 "encoding/json/v2"
	"errors"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/jsonschema"
	"github.com/Tangerg/scope/session"
)

func TestTurnRequiresAnAdmittedIntent(t *testing.T) {
	var zero session.TurnIntent
	if err := zero.Matches(zero); !errors.Is(err, session.ErrInvalidTurnIntent) {
		t.Fatalf("matched unadmitted inputs: %v", err)
	}
	if _, err := (session.TurnCompletion{}).TranscriptFor(zero); !errors.Is(err, session.ErrInvalidTurnIntent) {
		t.Fatalf("completed an unadmitted turn: %v", err)
	}
	if _, err := jsonv2.Marshal(zero); !errors.Is(err, session.ErrInvalidTurnIntent) {
		t.Fatalf("encoded an unadmitted turn: %v", err)
	}

	user := chat.NewUserMessage(chat.NewTextPart("question"))
	for _, cfg := range []session.TurnConfig{
		{Binding: "model", User: user},
		{RunRef: "run", Binding: " model", User: user},
		{RunRef: "run", Binding: "model", User: chat.NewAssistantMessage(chat.NewTextPart("answer"))},
		{RunRef: "run", Binding: "model", System: []chat.Message{user}, User: user},
		{RunRef: "run", Binding: "model", System: []chat.Message{{Role: chat.RoleSystem}}, User: user},
		{RunRef: "run", Binding: "model", User: chat.Message{Role: chat.RoleUser}},
		{RunRef: "run", Binding: "model", User: user, Options: chat.Options{TopK: new(int64(0))}},
	} {
		if got, err := session.NewTurnIntent(cfg); !errors.Is(err, session.ErrInvalidTurnIntent) || got.Validate() == nil {
			t.Fatalf("admitted invalid config %+v: %v", cfg, err)
		}
	}
}

func TestTurnIntentKeepsExplicitOverridesAcrossStorage(t *testing.T) {
	cfg := session.TurnConfig{
		RunRef: "run", Binding: "model", User: chat.NewUserMessage(chat.NewTextPart("question")),
		Options: chat.Options{Stop: []string{}, Temperature: new(0.0)},
	}
	intent, err := session.NewTurnIntent(cfg)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := jsonv2.Marshal(intent)
	if err != nil {
		t.Fatal(err)
	}
	schema, err := jsonschema.For[session.TurnIntent]()
	if err != nil {
		t.Fatal(err)
	}
	if err = schema.Validate(wire); err != nil {
		t.Fatalf("schema rejected %s: %v", wire, err)
	}
	var restored session.TurnIntent
	if err = jsonv2.Unmarshal(wire, &restored); err != nil {
		t.Fatal(err)
	}
	if err = intent.Matches(restored); err != nil {
		t.Fatalf("different intent after decoding %s: %v", wire, err)
	}
	cfg.Options.Stop = nil
	withoutOverride, err := session.NewTurnIntent(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err = restored.Matches(withoutOverride); !errors.Is(err, session.ErrTurnConflict) {
		t.Fatalf("missing and empty stop override compared equal: %v", err)
	}

	const user = `"user":{"role":"user","parts":[{"kind":"text","text":"question"}]}`
	for _, malformed := range []string{
		`null`, `{}`, `{"binding":"model","run_ref":"run","user":null}`,
		`{"binding":"","run_ref":"run",` + user + `}`,
		`{"binding":"model","run_ref":"run","user":{"role":"assistant","parts":[{"kind":"text","text":"answer"}]}}`,
		`{"binding":"model","run_ref":"run","unknown":true,` + user + `}`,
		`{"binding":"model","run_ref":"run","options":null,` + user + `}`,
		`{"binding":"model","run_ref":"run","options":{"top_k":0},` + user + `}`,
	} {
		if err = jsonv2.Unmarshal([]byte(malformed), &restored); !errors.Is(err, session.ErrInvalidTurnIntent) {
			t.Fatalf("invalid intent %s: %v", malformed, err)
		}
		if err = restored.Matches(intent); err != nil {
			t.Fatalf("failed decode replaced the previous intent: %v", err)
		}
	}
}
