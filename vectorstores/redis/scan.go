package redis

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	goredis "github.com/redis/go-redis/v9"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

const scanCursorStart = "0"

type scanGrant struct {
	meter *vectorstore.ScanMeter
	grant vectorstore.ScanBudget
}

// SCAN COUNT is only a hint. Reject an oversized page on the master before
// returning key names to the caller. Cursor/control bytes are protocol overhead.
const scanKeyPage = `
local r = redis.call('SCAN',ARGV[1],'MATCH',ARGV[2],'COUNT',ARGV[3])
if #r[2] > tonumber(ARGV[4]) then return {-1} end
local n=0
for _,key in ipairs(r[2]) do n=n+#key end
if n > tonumber(ARGV[5]) then return {-1} end
return {r[1],r[2]}
`

// A key without metadata was not written by this store; a missing key was
// deleted since SCAN named it.
const measureMetadata = `
local bytes=redis.call('HSTRLEN',KEYS[1],ARGV[1])
if bytes==0 and redis.call('EXISTS',KEYS[1])==1 then return -1 end
return bytes
`

// A concurrent size change invalidates admission; equal-size replacements are
// legal (this is not a snapshot).
const readMeasuredMetadata = `
if redis.call('HSTRLEN',KEYS[1],ARGV[1])~=tonumber(ARGV[2]) then return -1 end
return redis.call('HGET',KEYS[1],ARGV[1])
`

func (s *scanGrant) selectRecords(ctx context.Context, store *Store, p filter.Predicate) (map[string]string, error) {
	scan := &keyScan{grant: s, store: store, predicate: p, seen: make(map[string]bool), selected: make(map[string]string)}
	if err := store.scanNodes(ctx, func(ctx context.Context, client *goredis.Client) error { return scan.node(ctx, client) }); err != nil {
		return nil, err
	}
	return scan.selected, nil
}

// keyScan selects the namespace's documents that satisfy a predicate across
// every node. Nodes run concurrently, so seen and selected are guarded by mu.
type keyScan struct {
	grant     *scanGrant
	store     *Store
	predicate filter.Predicate
	mu        sync.Mutex
	seen      map[string]bool
	selected  map[string]string
}

// node walks one node's keyspace; SCAN starts and ends at cursor zero.
func (k *keyScan) node(ctx context.Context, c *goredis.Client) error {
	pattern := strings.NewReplacer("\\", "\\\\", "*", "\\*", "?", "\\?", "[", "\\[", "]", "\\]").Replace(k.store.schema.prefix) + "*"
	cursor := scanCursorStart
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		next, keys, err := k.page(ctx, c, cursor, pattern)
		if err != nil {
			return err
		}
		if err := k.consider(ctx, c, k.claim(keys)); err != nil {
			return err
		}
		if next == scanCursorStart {
			return nil
		}
		cursor = next
	}
}

func (k *keyScan) page(ctx context.Context, c *goredis.Client, cursor, pattern string) (string, []string, error) {
	budget := k.grant.grant
	page, err := c.Eval(ctx, scanKeyPage, nil, cursor, pattern, min(filterPageSize, budget.MaxRecords), budget.MaxRecords, budget.MaxBytes).Slice()
	if err != nil {
		return "", nil, err
	}
	if len(page) == 1 && page[0] == int64(-1) {
		return "", nil, vectorstore.ErrScanBudget
	}
	if len(page) != 2 {
		return "", nil, errors.New("redis: malformed SCAN page")
	}
	next, ok := page[0].(string)
	if !ok {
		return "", nil, errors.New("redis: malformed SCAN cursor")
	}
	if _, err := strconv.ParseUint(next, 10, 64); err != nil {
		return "", nil, err
	}
	values, ok := page[1].([]any)
	if !ok {
		return "", nil, fmt.Errorf("redis: malformed SCAN keys %T", page[1])
	}
	keys := make([]string, len(values))
	for index, value := range values {
		key, ok := value.(string)
		if !ok || !strings.HasPrefix(key, k.store.schema.prefix) || len(key) == len(k.store.schema.prefix) {
			return "", nil, errors.New("redis: invalid key in native namespace")
		}
		keys[index] = key
	}
	return next, keys, nil
}

// claim returns the keys no page has named yet; SCAN may repeat a key.
func (k *keyScan) claim(keys []string) []string {
	k.mu.Lock()
	defer k.mu.Unlock()
	return slices.DeleteFunc(keys, func(key string) bool {
		repeated := k.seen[key]
		k.seen[key] = true
		return repeated
	})
}

// consider charges the grant for one page's keys and metadata before reading
// that metadata, then selects the keys that satisfy the predicate.
func (k *keyScan) consider(ctx context.Context, c *goredis.Client, keys []string) error {
	present, sizes, err := k.admit(ctx, c, keys)
	if err != nil {
		return err
	}
	pipe := c.Pipeline()
	replies := make([]*goredis.Cmd, len(present))
	for index, key := range present {
		replies[index] = pipe.Eval(ctx, readMeasuredMetadata, []string{key}, metadataField, sizes[index])
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	for index, key := range present {
		facts, ok := replies[index].Val().(string)
		if !ok {
			return fmt.Errorf("redis: metadata of %q changed during the scan", key)
		}
		var member document.Document
		if err := member.UnmarshalStoredMetadata([]byte(facts)); err != nil {
			return fmt.Errorf("redis: decode metadata of %q: %w", key, err)
		}
		accept, err := filter.Match(k.predicate, member.Metadata)
		if err != nil {
			return err
		}
		if accept {
			k.mu.Lock()
			k.selected[key] = facts
			k.mu.Unlock()
		}
	}
	return nil
}

// admit charges every key, and returns those that still exist with the
// metadata size each was charged for.
func (k *keyScan) admit(ctx context.Context, c *goredis.Client, keys []string) ([]string, []int64, error) {
	pipe := c.Pipeline()
	replies := make([]*goredis.Cmd, len(keys))
	for index, key := range keys {
		replies[index] = pipe.Eval(ctx, measureMetadata, []string{key}, metadataField)
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return nil, nil, err
	}
	present, sizes := make([]string, 0, len(keys)), make([]int64, 0, len(keys))
	for index, key := range keys {
		size, err := replies[index].Int64()
		if err != nil {
			return nil, nil, err
		}
		if size < 0 {
			return nil, nil, fmt.Errorf("redis: HASH %q has no metadata", key)
		}
		if err := k.grant.meter.Charge(int64(len(key)) + size); err != nil {
			return nil, nil, err
		}
		if size > 0 {
			present, sizes = append(present, key), append(sizes, size)
		}
	}
	return present, sizes, nil
}
