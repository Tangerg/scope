package redis

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	sdkredis "github.com/redis/go-redis/v9"
	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/session"
)

const DefaultKeyPrefix = "chat:history:"

//go:embed session.lua
var historyScript string

const (
	operationAppend        = "append"
	operationRead          = "read"
	operationClear         = "clear"
	operationVisible       = "visible"
	scriptAccepted   int64 = 1
	scriptAbsent     int64 = 0
	scriptConflict   int64 = -1
	scriptClosed     int64 = -2
)

var scanPatternEscaper = strings.NewReplacer(
	`\`, `\\`,
	`*`, `\*`,
	`?`, `\?`,
	`[`, `\[`,
	`]`, `\]`,
)

type Client interface {
	Eval(context.Context, string, []string, ...any) *sdkredis.Cmd
}

type StoreConfig struct {
	Client Client

	// ScanNodes calls its function with every master that holds keys of Client,
	// and fails if one is unavailable. For a cluster use
	// [sdkredis.ClusterClient.ForEachMaster]. [sdkredis.Ring.ForEachShard] does
	// not suit, because it skips a shard that is down.
	ScanNodes func(context.Context, func(context.Context, *sdkredis.Client) error) error

	// KeyPrefix starts every key and cannot contain a brace. Empty selects
	// [DefaultKeyPrefix].
	KeyPrefix string

	// TTL is how long the messages of a conversation stay after its last
	// append. Zero keeps them forever.
	TTL time.Duration
}

func (s StoreConfig) Validate() error {
	if lo.IsNil(s.Client) {
		return errors.New("redis: client is required")
	}
	if s.ScanNodes == nil {
		return errors.New("redis: complete keyspace node enumeration is required")
	}
	if s.TTL < 0 {
		return errors.New("redis: TTL must not be negative")
	}
	return (conversationKeyspace{prefix: s.KeyPrefix}).validate()
}

var (
	_ session.Store  = (*Store)(nil)
	_ session.Lister = (*Store)(nil)
)

type Store struct {
	client    Client
	scanNodes func(context.Context, func(context.Context, *sdkredis.Client) error) error
	keys      conversationKeyspace
	ttl       time.Duration
}

func NewStore(_ context.Context, config StoreConfig) (*Store, error) {
	if err := config.Validate(); err != nil {
		return nil, err
	}
	if config.KeyPrefix == "" {
		config.KeyPrefix = DefaultKeyPrefix
	}
	return &Store{
		client:    config.Client,
		scanNodes: config.ScanNodes,
		keys:      conversationKeyspace{prefix: config.KeyPrefix},
		ttl:       config.TTL,
	}, nil
}

func (s *Store) scriptKeys(id session.ConversationID) []string {
	return []string{s.keys.messages(id), s.keys.ledger(id)}
}

func (s *Store) Append(ctx context.Context, batch session.Batch) (session.Receipt, error) {
	if err := ctx.Err(); err != nil {
		return session.Receipt{}, err
	}
	if err := batch.Validate(); err != nil {
		return session.Receipt{}, err
	}
	receipt := batch.Receipt()
	ttl := int64(0)
	if s.ttl > 0 {
		ttl = max(1, s.ttl.Milliseconds())
	}
	status, err := s.client.Eval(ctx, historyScript, s.scriptKeys(receipt.ConversationID), operationAppend, receipt.ID.String(), receipt.Digest, batch.Transcript().JSON(), ttl).Int64()
	if err != nil {
		return session.Receipt{}, fmt.Errorf("redis: append batch: %w", err)
	}
	switch status {
	case scriptConflict:
		return session.Receipt{}, session.ErrAppendConflict
	case scriptClosed:
		return session.Receipt{}, session.ErrConversationClosed
	case scriptAccepted:
		return receipt, nil
	default:
		return session.Receipt{}, fmt.Errorf("redis: unexpected append acknowledgment %d", status)
	}
}

func (s *Store) Read(ctx context.Context, conversationID session.ConversationID) ([]chat.Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := conversationID.Validate(); err != nil {
		return nil, err
	}
	encoded, err := s.client.Eval(ctx, historyScript, s.scriptKeys(conversationID), operationRead).StringSlice()
	if err != nil {
		return nil, fmt.Errorf("redis: read batches: %w", err)
	}
	messages := []chat.Message{}
	for index, raw := range encoded {
		batch, err := session.DecodeMessages([]byte(raw))
		if err != nil {
			return nil, fmt.Errorf("redis: decode batch %d: %w", index, err)
		}
		messages = append(messages, batch...)
	}
	return messages, nil
}

func (s *Store) Clear(ctx context.Context, conversationID session.ConversationID) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := conversationID.Validate(); err != nil {
		return err
	}
	status, err := s.client.Eval(ctx, historyScript, s.scriptKeys(conversationID), operationClear).Int64()
	if err != nil {
		return fmt.Errorf("redis: close conversation: %w", err)
	}
	if status != scriptAccepted {
		return fmt.Errorf("redis: unexpected clear acknowledgment %d", status)
	}
	return nil
}

type keyScanner interface {
	Scan(ctx context.Context, cursor uint64, match string, count int64) *sdkredis.ScanCmd
}

// Conversations scans the whole keyspace.
func (s *Store) Conversations(ctx context.Context) ([]session.ConversationID, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	collector := &conversationCollector{
		keys:  s.keys,
		match: s.keys.pattern(),
		ids:   make(map[session.ConversationID]struct{}),
	}

	if err := s.scanNodes(ctx, collector.scanNode); err != nil {
		return nil, fmt.Errorf("redis: list conversations: scan keyspace: %w", err)
	}
	candidates := collector.sorted()
	visible := candidates[:0]
	for _, id := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		status, err := s.client.Eval(ctx, historyScript, s.scriptKeys(id), operationVisible).Int64()
		if err != nil {
			return nil, fmt.Errorf("redis: list conversations: check visibility: %w", err)
		}
		switch status {
		case scriptAccepted:
			visible = append(visible, id)
		case scriptAbsent, scriptClosed:
		default:
			return nil, fmt.Errorf("redis: unexpected conversation visibility %d", status)
		}
	}
	return visible, nil
}

type conversationCollector struct {
	keys  conversationKeyspace
	match string

	mu  sync.Mutex
	ids map[session.ConversationID]struct{}
}

func (c *conversationCollector) scanNode(ctx context.Context, node *sdkredis.Client) error {
	if node == nil {
		return errors.New("redis: keyspace enumeration supplied a nil node")
	}
	return c.scan(ctx, node)
}

func (c *conversationCollector) scan(ctx context.Context, scanner keyScanner) error {
	var cursor uint64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		keys, next, err := scanner.Scan(ctx, cursor, c.match, 0).Result()
		if err != nil {
			return fmt.Errorf("redis: list conversations: scan keys: %w", err)
		}
		if err := c.collect(keys); err != nil {
			return err
		}

		if next == 0 {
			return nil
		}
		cursor = next
	}
}

func (c *conversationCollector) collect(keys []string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	for _, key := range keys {
		conversationID, ok, err := c.keys.conversation(key)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		c.ids[conversationID] = struct{}{}
	}
	return nil
}

func (c *conversationCollector) sorted() []session.ConversationID {
	c.mu.Lock()
	defer c.mu.Unlock()

	ids := make([]session.ConversationID, 0, len(c.ids))
	for id := range c.ids {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}
