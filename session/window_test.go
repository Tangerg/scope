package session_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	toolcontract "github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/session"
	"github.com/Tangerg/scope/session/inmemory"
)

func TestNewWindowReaderValidatesConstruction(t *testing.T) {
	if _, err := session.NewWindowReader(nil, 1); !errors.Is(err, session.ErrNilReader) {
		t.Fatalf("nil reader error = %v", err)
	}
	var typedNil *inmemory.Store
	if _, err := session.NewWindowReader(typedNil, 1); !errors.Is(err, session.ErrNilReader) {
		t.Fatalf("typed-nil reader error = %v", err)
	}
	if _, err := session.NewWindowReader(new(inmemory.Store), 0); !errors.Is(err, session.ErrInvalidWindow) {
		t.Fatalf("invalid limit error = %v", err)
	}
}

func TestWindowReaderKeepsRecentTurns(t *testing.T) {
	base := new(inmemory.Store)
	var messages []chat.Message
	for _, text := range []string{"one", "two", "three", "four"} {
		messages = append(messages, chat.NewUserMessage(chat.NewTextPart(text)))
	}
	if _, err := appendMessages(t, base, "c", messages...); err != nil {
		t.Fatal(err)
	}
	window, err := session.NewWindowReader(base, 2)
	if err != nil {
		t.Fatal(err)
	}
	got, err := window.Read(t.Context(), "c")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Text() != "three" || got[1].Text() != "four" {
		t.Fatalf("window = %#v", got)
	}
}

func TestWindowReaderKeepsCompleteToolTurn(t *testing.T) {
	base := new(inmemory.Store)
	messages := []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("old question")),
		chat.NewAssistantMessage(chat.NewTextPart("old answer")),
		chat.NewUserMessage(chat.NewTextPart("new question")),
		chat.NewAssistantMessage(
			chat.NewReasoningPart("inspect first", []byte("signature")),
			chat.NewToolCallPart(chat.ToolCall{ID: "call-a", Name: "read", Arguments: `{}`}),
			chat.NewToolCallPart(chat.ToolCall{ID: "call-b", Name: "search", Arguments: `{}`}),
		),
		chat.NewToolMessage(
			chat.ToolResult{ID: "call-a", Name: "read", Output: toolcontract.NewTextOutput("a")},
			chat.ToolResult{ID: "call-b", Name: "search", Output: toolcontract.NewTextOutput("b")},
		),
		chat.NewAssistantMessage(chat.NewTextPart("new answer")),
	}
	if _, err := appendMessages(t, base, "c", messages...); err != nil {
		t.Fatal(err)
	}
	window, err := session.NewWindowReader(base, 4)
	if err != nil {
		t.Fatal(err)
	}
	got, err := window.Read(t.Context(), "c")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("len(window) = %d, want 4", len(got))
	}
	for i := range got {
		if got[i].Role != messages[i+2].Role || got[i].Text() != messages[i+2].Text() {
			t.Fatalf("window[%d] = %#v, want %#v", i, got[i], messages[i+2])
		}
	}
	newer := []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("follow up")),
		chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "call-a", Name: "read", Arguments: "{}"})),
		chat.NewToolMessage(chat.ToolResult{ID: "call-a", Name: "read", Output: toolcontract.NewTextOutput("a")}),
	}
	if _, err := appendMessages(t, base, "c", newer...); err != nil {
		t.Fatal(err)
	}
	if got, err := window.Read(t.Context(), "c"); !errors.Is(err, session.ErrInvalidWindow) || !errors.Is(err, chat.ErrContextReplay) || got != nil {
		t.Fatalf("newer call displaced a signed turn: got %v, err %v", got, err)
	}
}

func TestWindowReaderRejectsSplitNewestTurn(t *testing.T) {
	base := new(inmemory.Store)
	messages := []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("question")),
		chat.NewAssistantMessage(chat.NewToolCallPart(chat.ToolCall{ID: "call", Name: "read", Arguments: `{}`})),
		chat.NewToolMessage(chat.ToolResult{ID: "call", Name: "read", Output: toolcontract.NewTextOutput("result")}),
	}
	if _, err := appendMessages(t, base, "c", messages...); err != nil {
		t.Fatal(err)
	}
	window, err := session.NewWindowReader(base, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := window.Read(t.Context(), "c"); !errors.Is(err, session.ErrWindowTooSmall) || !strings.Contains(err.Error(), "3 messages") {
		t.Fatalf("Read error = %v, want ErrWindowTooSmall for the whole 3-message turn", err)
	}
}

func TestWindowReaderKeepsLeadingHistoryAsOneTurn(t *testing.T) {
	store := new(inmemory.Store)
	assistant := chat.NewAssistantMessage(chat.NewTextPart("answer"))
	user := chat.NewUserMessage(chat.NewTextPart("question"))
	window, err := session.NewWindowReader(store, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = appendMessages(t, store, "c", assistant, assistant, assistant); err != nil {
		t.Fatal(err)
	}
	if _, err = window.Read(t.Context(), "c"); !errors.Is(err, session.ErrWindowTooSmall) {
		t.Fatalf("three leading assistant messages in a two-message window: %v", err)
	}
	if _, err = appendMessages(t, store, "c", user); err != nil {
		t.Fatal(err)
	}
	got, err := window.Read(t.Context(), "c")
	if err != nil || len(got) != 1 || got[0].Text() != user.Text() {
		t.Fatalf("window cutting into the leading turn = %v, %v", got, err)
	}
}

func TestWindowReaderPreservesStandaloneNewestUserTurn(t *testing.T) {
	base := new(inmemory.Store)
	messages := []chat.Message{
		chat.NewUserMessage(chat.NewTextPart("old question")),
		chat.NewAssistantMessage(chat.NewTextPart("old answer")),
		chat.NewUserMessage(chat.NewTextPart("new question")),
	}
	if _, err := appendMessages(t, base, "c", messages...); err != nil {
		t.Fatal(err)
	}
	window, err := session.NewWindowReader(base, 1)
	if err != nil {
		t.Fatal(err)
	}
	got, err := window.Read(t.Context(), "c")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Role != chat.RoleUser || got[0].Text() != "new question" {
		t.Fatalf("window = %#v", got)
	}
}

func TestWindowReaderExposesOnlyReadAuthority(t *testing.T) {
	base := new(inmemory.Store)
	window, err := session.NewWindowReader(base, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, writes := any(window).(session.Writer); writes {
		t.Fatal("read projection acquired write authority")
	}
	if _, clears := any(window).(session.Clearer); clears {
		t.Fatal("read projection acquired clear authority")
	}
	middleware, err := session.NewMiddleware(session.MiddlewareConfig{Reader: window, Writer: base, ConversationID: "window"})
	if err != nil {
		t.Fatal(err)
	}
	model := middleware.Call(chat.ModelFunc(func(context.Context, *chat.Request) (*chat.Response, error) {
		return response(chat.NewAssistantMessage(chat.NewTextPart("answer"))), nil
	}))
	if _, err := model.Call(t.Context(), mustRequest(t, chat.NewUserMessage(chat.NewTextPart("question")))); err != nil {
		t.Fatal(err)
	}
	if messages, err := window.Read(t.Context(), "window"); err != nil || len(messages) != 2 {
		t.Fatalf("explicit reader/writer composition lost the completed turn: %v %v", messages, err)
	}
}

func TestWindowReaderLargeLimitUsesOnlyActualHistory(t *testing.T) {
	base := new(inmemory.Store)
	window, err := session.NewWindowReader(base, int(^uint(0)>>1))
	if err != nil {
		t.Fatal(err)
	}
	for count := range 3 {
		got, err := window.Read(t.Context(), "conversation")
		if err != nil || got == nil || len(got) != count {
			t.Fatalf("Read after %d writes = %v, %v", count, got, err)
		}
		if _, err := appendMessages(t, base, "conversation", chat.NewUserMessage(chat.NewTextPart("turn"))); err != nil {
			t.Fatal(err)
		}
	}
}
