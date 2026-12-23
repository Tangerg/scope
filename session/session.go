package session

import (
	"context"
	"errors"

	"github.com/Tangerg/scope/core/chat"
)

var (
	ErrNilReader = errors.New("session: nil reader")
	ErrNilWriter = errors.New("session: nil writer")
)

type Reader interface {
	// Read returns the messages of a conversation in order. The caller owns
	// them. The result is empty but not nil for an unknown or closed
	// conversation.
	Read(ctx context.Context, conversationID ConversationID) ([]chat.Message, error)
}

type Writer interface {
	// Append adds all messages of batch to the conversation or none. The order
	// of concurrent batches is unspecified.
	//
	// Another Append of the same batch returns the same receipt and adds
	// nothing. A batch with other messages under the same ID returns
	// [ErrAppendConflict], and a closed conversation returns
	// [ErrConversationClosed]. After any other error without a valid receipt
	// the outcome is unknown: retry with the same batch, never under a new ID.
	//
	// A store checks that the conversation is open, records the ID, and adds
	// the messages in one atomic step. If its messages expire, the IDs stay as
	// long as the conversation is open.
	Append(ctx context.Context, batch Batch) (Receipt, error)
}

type ReadWriter interface {
	Reader
	Writer
}

type Clearer interface {
	// Clear closes a conversation forever, even one without messages. A closed
	// conversation has no messages, is not listed, and refuses every append
	// with [ErrConversationClosed], even the retry of a committed batch.
	//
	// Clear returns nil only after it has deleted the messages. If only the
	// deletion fails, the conversation is closed, and another Clear deletes the
	// rest. A store keeps the record of the closed conversation forever, but it
	// can drop the append IDs.
	Clear(ctx context.Context, conversationID ConversationID) error
}

type Store interface {
	ReadWriter
	Clearer
}

type Lister interface {
	// Conversations returns the ID of each open conversation once, in lexical
	// order. The caller owns the slice, which is empty but not nil for an empty
	// store. A conversation created during the call can be missing.
	Conversations(ctx context.Context) ([]ConversationID, error)
}
