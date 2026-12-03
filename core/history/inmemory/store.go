package inmemory

import (
	"context"
	"slices"
	"sync"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/history"
)

var (
	_ history.Store  = (*Store)(nil)
	_ history.Lister = (*Store)(nil)
)

// Store holds messages, append receipts, and closed identities under one lock.
// Its zero value is usable. All records are lost when the process exits.
type Store struct {
	mu            sync.RWMutex
	conversations map[history.ConversationID]conversation
}

type conversation struct {
	messages []chat.Message
	appends  map[history.AppendID]string
	closed   bool
}

func (s *Store) Append(ctx context.Context, batch history.Batch) (history.Receipt, error) {
	if err := ctx.Err(); err != nil {
		return history.Receipt{}, err
	}
	if err := batch.Validate(); err != nil {
		return history.Receipt{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return history.Receipt{}, err
	}
	if s.conversations == nil {
		s.conversations = make(map[history.ConversationID]conversation)
	}
	id := batch.ConversationID()
	stored := s.conversations[id]
	if stored.closed {
		return history.Receipt{}, history.ErrConversationClosed
	}
	if digest, found := stored.appends[batch.ID()]; found {
		if digest != batch.Digest() {
			return history.Receipt{}, history.ErrAppendConflict
		}
		return batch.Receipt(), nil
	}
	if stored.appends == nil {
		stored.appends = make(map[history.AppendID]string)
	}
	stored.messages = append(stored.messages, batch.Messages()...)
	stored.appends[batch.ID()] = batch.Digest()
	s.conversations[id] = stored
	return batch.Receipt(), nil
}

func (s *Store) Read(ctx context.Context, conversationID history.ConversationID) ([]chat.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := conversationID.Validate(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	// Appends write past this prefix and Clear replaces the record. Its
	// elements stay immutable while we clone them for the caller.
	stored := s.conversations[conversationID].messages
	s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	messages := make([]chat.Message, len(stored))
	for index := range stored {
		messages[index] = stored[index].Clone()
	}
	return messages, nil
}

func (s *Store) Clear(ctx context.Context, conversationID history.ConversationID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := conversationID.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.conversations == nil {
		s.conversations = make(map[history.ConversationID]conversation)
	}
	s.conversations[conversationID] = conversation{closed: true}
	return nil
}

func (s *Store) Conversations(ctx context.Context) ([]history.ConversationID, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	if err := ctx.Err(); err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	ids := make([]history.ConversationID, 0, len(s.conversations))
	for id, stored := range s.conversations {
		if !stored.closed {
			ids = append(ids, id)
		}
	}
	s.mu.RUnlock()
	slices.Sort(ids)
	return ids, nil
}
