package inmemory

import (
	"context"
	"slices"
	"sync"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
)

var (
	_ session.Store        = (*Store)(nil)
	_ session.Lister       = (*Store)(nil)
	_ session.ContextStore = (*Store)(nil)
	_ session.RangeReader  = (*Store)(nil)
	_ session.TurnStore    = (*Store)(nil)
)

// Store holds messages, append receipts, and closed identities under one lock.
// Its zero value is usable. All records are lost when the process exits.
type Store struct {
	mu            sync.RWMutex
	conversations map[session.ConversationID]conversation
}

type conversation struct {
	messages   []chat.Message
	appends    map[session.AppendID]string
	compaction session.Compaction
	completed  map[session.TurnID]session.Turn
	active     *session.Turn
	closed     bool
}

func (c conversation) turn(id session.TurnID) (session.Turn, bool) {
	if c.active != nil && c.active.ID == id {
		return *c.active, true
	}
	turn, ok := c.completed[id]
	return turn, ok
}

func (c conversation) context() session.ContextView {
	view := session.ContextView{Revision: session.ViewRevision{Head: session.Cursor(len(c.messages))}}
	view.Revision.Covered, view.Summary = c.compaction.Covered, c.compaction.Summary
	view.Messages = c.messages[view.Revision.Covered:]
	return view
}

func (s *Store) Append(ctx context.Context, batch session.Batch) (session.Receipt, error) {
	if err := ctx.Err(); err != nil {
		return session.Receipt{}, err
	}
	if err := batch.Validate(); err != nil {
		return session.Receipt{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return session.Receipt{}, err
	}
	if s.conversations == nil {
		s.conversations = make(map[session.ConversationID]conversation)
	}
	id := batch.ConversationID()
	stored := s.conversations[id]
	if stored.closed {
		return session.Receipt{}, session.ErrConversationClosed
	}
	if digest, found := stored.appends[batch.ID()]; found {
		if digest != batch.Digest() {
			return session.Receipt{}, session.ErrAppendConflict
		}
		return batch.Receipt(), nil
	}
	if stored.active != nil {
		return session.Receipt{}, session.ErrTurnInProgress
	}
	if stored.appends == nil {
		stored.appends = make(map[session.AppendID]string)
	}
	stored.messages = append(stored.messages, batch.Messages()...)
	stored.appends[batch.ID()] = batch.Digest()
	s.conversations[id] = stored
	return batch.Receipt(), nil
}

func (s *Store) Read(ctx context.Context, conversationID session.ConversationID) ([]chat.Message, error) {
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
	return cloneMessages(stored), nil
}

func (s *Store) ReadRange(ctx context.Context, id session.ConversationID, query session.Range) (session.Page, error) {
	if err := id.Validate(); err != nil {
		return session.Page{}, err
	}
	if err := query.Validate(); err != nil {
		return session.Page{}, err
	}
	s.mu.RLock()
	stored := s.conversations[id]
	s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return session.Page{}, err
	}
	if stored.closed {
		return session.Page{}, session.ErrConversationClosed
	}
	head := session.Cursor(len(stored.messages))
	if query.After > head {
		return session.Page{}, session.ErrInvalidRange
	}
	end := query.After + min(session.Cursor(query.Limit), head-query.After)
	return session.Page{Messages: cloneMessages(stored.messages[query.After:end]), Next: end, Head: head}, nil
}

func (s *Store) View(ctx context.Context, id session.ConversationID) (session.ContextView, error) {
	if err := id.Validate(); err != nil {
		return session.ContextView{}, err
	}
	s.mu.RLock()
	stored := s.conversations[id]
	s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return session.ContextView{}, err
	}
	if stored.closed {
		return session.ContextView{}, session.ErrConversationClosed
	}
	view := stored.context()
	view.Messages = cloneMessages(view.Messages)
	return view, nil
}

func (s *Store) Compact(ctx context.Context, id session.ConversationID, compaction session.Compaction) error {
	if err := id.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	stored := s.conversations[id]
	if stored.closed {
		return session.ErrConversationClosed
	}
	if err := compaction.ValidateFor(stored.context()); err != nil {
		return err
	}
	stored.compaction = compaction
	s.conversations[id] = stored
	return nil
}

func (s *Store) BeginTurn(ctx context.Context, request session.TurnRequest) (session.Turn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return session.Turn{}, err
	}
	stored := s.conversations[request.Conversation]
	if stored.closed {
		return session.Turn{}, session.ErrConversationClosed
	}
	if previous, found := stored.turn(request.ID); found {
		if err := previous.Matches(request); err != nil {
			return session.Turn{}, err
		}
		return previous.Clone(), nil
	}
	if stored.active != nil {
		return session.Turn{}, session.ErrTurnInProgress
	}
	turn, err := session.AcceptTurn(request, stored.context())
	if err != nil {
		return session.Turn{}, err
	}
	if s.conversations == nil {
		s.conversations = make(map[session.ConversationID]conversation)
	}
	stored.active = &turn
	s.conversations[request.Conversation] = stored
	return turn.Clone(), nil
}

func (s *Store) LoadTurn(ctx context.Context, id session.ConversationID, turnID session.TurnID) (session.Turn, error) {
	if err := id.Validate(); err != nil {
		return session.Turn{}, err
	}
	if err := turnID.Validate(); err != nil {
		return session.Turn{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return session.Turn{}, err
	}
	stored := s.conversations[id]
	if stored.closed {
		return session.Turn{}, session.ErrConversationClosed
	}
	turn, found := stored.turn(turnID)
	if !found {
		return session.Turn{}, session.ErrTurnNotFound
	}
	return turn.Clone(), nil
}

func (s *Store) CompleteTurn(ctx context.Context, completion session.TurnCompletion) error {
	if err := completion.Validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	stored := s.conversations[completion.Conversation]
	if stored.closed {
		return session.ErrConversationClosed
	}
	turn, found := stored.turn(completion.ID)
	if !found {
		return session.ErrTurnNotFound
	}
	batch, err := completion.BatchFor(turn)
	if err != nil {
		return err
	}
	if turn.CompletionDigest != "" {
		if batch.Digest() != turn.CompletionDigest {
			return session.ErrTurnConflict
		}
		return nil
	}
	stored.messages = append(stored.messages, batch.Messages()...)
	turn.CompletionDigest = batch.Digest()
	if stored.completed == nil {
		stored.completed = make(map[session.TurnID]session.Turn)
	}
	stored.completed[completion.ID] = turn
	stored.active = nil
	s.conversations[completion.Conversation] = stored
	return nil
}

func cloneMessages(stored []chat.Message) []chat.Message {
	messages := make([]chat.Message, len(stored))
	for index := range stored {
		messages[index] = stored[index].Clone()
	}
	return messages
}

func (s *Store) Clear(ctx context.Context, conversationID session.ConversationID) error {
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
		s.conversations = make(map[session.ConversationID]conversation)
	}
	s.conversations[conversationID] = conversation{closed: true}
	return nil
}

func (s *Store) Conversations(ctx context.Context) ([]session.ConversationID, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.RLock()
	if err := ctx.Err(); err != nil {
		s.mu.RUnlock()
		return nil, err
	}
	ids := make([]session.ConversationID, 0, len(s.conversations))
	for id, stored := range s.conversations {
		if !stored.closed {
			ids = append(ids, id)
		}
	}
	s.mu.RUnlock()
	slices.Sort(ids)
	return ids, nil
}
