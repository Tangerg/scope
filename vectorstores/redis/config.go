package redis

import (
	"context"
	"errors"
	"strings"

	sdkredis "github.com/redis/go-redis/v9"
	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/vectorstore"
)

const (
	Provider              = "redis"
	DefaultIndexName      = "scope-vector-index"
	contentField          = "content"
	embeddingField        = "embedding"
	metadataField         = "metadata_json"
	termsField            = "metadata_terms"
	DefaultWriteBatchSize = 256
	distanceFieldName     = "__vector_distance"
	vectorParamName       = "scope_query_vec"
)

// Client is implemented by the clients of go-redis, which must use RESP3.
type Client interface {
	Eval(context.Context, string, []string, ...any) *sdkredis.Cmd
	Do(context.Context, ...any) *sdkredis.Cmd
	Pipeline() sdkredis.Pipeliner
}

type StoreConfig struct {
	Client    Client
	IndexName string
	Space     vectorstore.SpaceID
	// ScanNodes calls its function with every master that holds keys of Client,
	// and fails if one is unavailable. For a cluster use
	// [sdkredis.ClusterClient.ForEachMaster]. [sdkredis.Ring.ForEachShard] does
	// not suit, because it skips a shard that is down.
	ScanNodes func(context.Context, func(context.Context, *sdkredis.Client) error) error
	// WriteBatchSize is the number of documents that Upsert writes in one
	// pipeline. Zero selects [DefaultWriteBatchSize].
	WriteBatchSize int
}

func (s StoreConfig) Validate() error {
	if lo.IsNil(s.Client) {
		return errors.New("redis: Client is required")
	}
	if s.ScanNodes == nil {
		return errors.New("redis: complete keyspace node enumeration is required")
	}
	if err := s.Space.Validate(); err != nil {
		return err
	}
	if s.WriteBatchSize < 0 {
		return errors.New("redis: WriteBatchSize cannot be negative")
	}
	if s.IndexName != "" && strings.TrimSpace(s.IndexName) != s.IndexName {
		return errors.New("redis: IndexName must not have surrounding whitespace")
	}
	return nil
}
