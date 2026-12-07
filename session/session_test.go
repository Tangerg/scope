package session_test

import (
	"errors"
	"testing"

	"github.com/Tangerg/scope/session"
)

func TestConversationIDValidation(t *testing.T) {
	for _, id := range []string{"", " padded", "padded ", "\tvalue", "value\x00", string([]byte{0xff})} {
		if _, err := session.NewConversationID(id); !errors.Is(err, session.ErrInvalidConversationID) {
			t.Fatalf("NewConversationID(%q) = %v", id, err)
		}
	}
	conversationID, err := session.NewConversationID("opaque/id:1")
	if err != nil {
		t.Fatal(err)
	}
	if conversationID.String() != "opaque/id:1" {
		t.Fatalf("ConversationID.String() = %q", conversationID.String())
	}
}
