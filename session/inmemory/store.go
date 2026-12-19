package inmemory

import (
	"context"
	"errors"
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

// Store orders each conversation independently. Its zero value is usable.
// All records are lost when the process exits.
type Store struct {
	mu sync.RWMutex
	// A nil entry permanently closes the identity. Clear detaches the record,
	// so an in-flight operation can never publish it back into the directory.
	conversations map[session.ConversationID]*conversation
}

type conversation struct {
	mu        sync.RWMutex
	history   history
	appends   map[session.AppendID]string
	completed map[session.TurnID]admission
	active    *admission
}

// Appends only extend the slice. Readers can detach a captured prefix after
// releasing the conversation lock.
type history struct {
	messages []chat.Message
	covered  session.Cursor
	summary  string
}

func (h *history) append(batch session.Batch) {
	h.messages = append(h.messages, batch.Messages()...)
}

func (h history) view() session.ContextView {
	return session.ContextView{
		Revision: session.ViewRevision{Head: session.Cursor(len(h.messages)), Covered: h.covered},
		Summary:  h.summary,
		Messages: h.messages[h.covered:],
	}
}

// The transcript is append-only. A turn freezes its bounds and the summary
// it saw, without retaining a separate copy of every earlier message.
type admission struct {
	request  session.TurnRequest
	revision session.ViewRevision
	summary  string
	digest   string
}

func (a admission) snapshot(messages []chat.Message) session.Turn {
	view := session.ContextView{
		Revision: a.revision,
		Summary:  a.summary,
		Messages: messages[a.revision.Covered:a.revision.Head],
	}
	return session.Turn{TurnRequest: a.request.Clone(), History: view.Prompt(), CompletionDigest: a.digest}
}

func (c *conversation) turn(id session.TurnID) (admission, bool) {
	if c.active != nil && c.active.request.ID == id {
		return *c.active, true
	}
	turn, ok := c.completed[id]
	return turn, ok
}

func (s *Store) lookup(ctx context.Context, id session.ConversationID) (*conversation, error) {
	s.mu.RLock()
	c, known := s.conversations[id]
	s.mu.RUnlock()
	if c != nil {
		return c, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if known {
		return nil, session.ErrConversationClosed
	}
	return nil, nil
}

func (s *Store) publishLocked(id session.ConversationID, c *conversation) {
	if s.conversations == nil {
		s.conversations = make(map[session.ConversationID]*conversation)
	}
	s.conversations[id] = c
}

// An initial writer holds its own lock before the record becomes visible.
// Waiting for an existing writer must never hold the directory lock.
func (s *Store) lockWriter(ctx context.Context, id session.ConversationID) (*conversation, error) {
	s.mu.Lock()
	c, known := s.conversations[id]
	if !known {
		defer s.mu.Unlock()
		c = new(conversation)
	} else {
		s.mu.Unlock()
		if c == nil {
			return nil, session.ErrConversationClosed
		}
	}
	c.mu.Lock()
	if err := ctx.Err(); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	if !known {
		s.publishLocked(id, c)
	}
	return c, nil
}

func (s *Store) snapshot(ctx context.Context, id session.ConversationID) (history, error) {
	c, err := s.lookup(ctx, id)
	if err != nil || c == nil {
		return history{}, err
	}
	c.mu.RLock()
	h := c.history
	c.mu.RUnlock()
	return h, ctx.Err()
}

func (s *Store) Append(ctx context.Context, batch session.Batch) (session.Receipt, error) {
	if err := ctx.Err(); err != nil {
		return session.Receipt{}, err
	}
	if err := batch.Validate(); err != nil {
		return session.Receipt{}, err
	}
	stored, err := s.lockWriter(ctx, batch.ConversationID())
	if err != nil {
		return session.Receipt{}, err
	}
	defer stored.mu.Unlock()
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
	stored.history.append(batch)
	stored.appends[batch.ID()] = batch.Digest()
	return batch.Receipt(), nil
}

func (s *Store) Read(ctx context.Context, conversationID session.ConversationID) ([]chat.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := conversationID.Validate(); err != nil {
		return nil, err
	}
	h, err := s.snapshot(ctx, conversationID)
	if errors.Is(err, session.ErrConversationClosed) {
		return []chat.Message{}, nil
	}
	if err != nil {
		return nil, err
	}
	return cloneMessages(h.messages), nil
}

func (s *Store) ReadRange(ctx context.Context, id session.ConversationID, query session.Range) (session.Page, error) {
	if err := id.Validate(); err != nil {
		return session.Page{}, err
	}
	if err := query.Validate(); err != nil {
		return session.Page{}, err
	}
	stored, err := s.snapshot(ctx, id)
	if err != nil {
		return session.Page{}, err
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
	h, err := s.snapshot(ctx, id)
	if err != nil {
		return session.ContextView{}, err
	}
	view := h.view()
	view.Messages = cloneMessages(view.Messages)
	return view, nil
}

func (s *Store) Compact(ctx context.Context, id session.ConversationID, compaction session.Compaction) error {
	if err := id.Validate(); err != nil {
		return err
	}
	c, err := s.lookup(ctx, id)
	if err != nil {
		return err
	}
	if c == nil {
		return compaction.ValidateFor(session.ContextView{})
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := compaction.ValidateFor(c.history.view()); err != nil {
		return err
	}
	c.history.covered = compaction.Covered
	c.history.summary = compaction.Summary
	return nil
}

func (s *Store) BeginTurn(ctx context.Context, request session.TurnRequest) (session.Turn, error) {
	if err := request.Validate(); err != nil {
		return session.Turn{}, err
	}
	if err := ctx.Err(); err != nil {
		return session.Turn{}, err
	}
	turn, messages, err := s.admit(ctx, request)
	if err != nil {
		return session.Turn{}, err
	}
	return turn.snapshot(messages), nil
}

func (s *Store) admit(ctx context.Context, request session.TurnRequest) (admission, []chat.Message, error) {
	c, err := s.lockWriter(ctx, request.Conversation)
	if err != nil {
		return admission{}, nil, err
	}
	defer c.mu.Unlock()
	if previous, found := c.turn(request.ID); found {
		return previous, c.history.messages, previous.request.Matches(request)
	}
	if c.active != nil {
		return admission{}, nil, session.ErrTurnInProgress
	}
	view := c.history.view()
	turn := admission{request: request.Clone(), revision: view.Revision, summary: view.Summary}
	c.active = &turn
	return turn, c.history.messages, nil
}

func (s *Store) LoadTurn(ctx context.Context, id session.ConversationID, turnID session.TurnID) (session.Turn, error) {
	if err := id.Validate(); err != nil {
		return session.Turn{}, err
	}
	if err := turnID.Validate(); err != nil {
		return session.Turn{}, err
	}
	c, err := s.lookup(ctx, id)
	if err != nil {
		return session.Turn{}, err
	}
	if c == nil {
		return session.Turn{}, session.ErrTurnNotFound
	}

	c.mu.RLock()
	turn, found := c.turn(turnID)
	messages := c.history.messages
	c.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return session.Turn{}, err
	}
	if !found {
		return session.Turn{}, session.ErrTurnNotFound
	}
	return turn.snapshot(messages), nil
}

func (s *Store) CompleteTurn(ctx context.Context, completion session.TurnCompletion) error {
	if err := completion.Validate(); err != nil {
		return err
	}
	stored, err := s.lookup(ctx, completion.Conversation)
	if err != nil {
		return err
	}
	if stored == nil {
		return session.ErrTurnNotFound
	}

	stored.mu.Lock()
	defer stored.mu.Unlock()
	if err = ctx.Err(); err != nil {
		return err
	}
	turn, found := stored.turn(completion.ID)
	if !found {
		return session.ErrTurnNotFound
	}
	batch, err := completion.BatchFor(session.Turn{TurnRequest: turn.request})
	if err != nil {
		return err
	}
	if turn.digest != "" {
		if batch.Digest() != turn.digest {
			return session.ErrTurnConflict
		}
		return nil
	}
	stored.history.append(batch)
	turn.digest = batch.Digest()
	if stored.completed == nil {
		stored.completed = make(map[session.TurnID]admission)
	}
	stored.completed[completion.ID] = turn
	stored.active = nil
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
	s.publishLocked(conversationID, nil)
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
		if stored != nil {
			ids = append(ids, id)
		}
	}
	s.mu.RUnlock()
	slices.Sort(ids)
	return ids, nil
}
