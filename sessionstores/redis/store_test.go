package redis_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	sdkredis "github.com/redis/go-redis/v9"

	"github.com/Tangerg/scope/sessionstores/redis"
)

func stubClient() *sdkredis.Client {
	return sdkredis.NewClient(&sdkredis.Options{Addr: "127.0.0.1:0"})
}

func noEnumeration(context.Context, func(context.Context, *sdkredis.Client) error) error {
	return errors.New("unexpected enumeration")
}

func TestNewStoreRequiresClient(t *testing.T) {
	config := redis.StoreConfig{}
	if err := config.Validate(); err == nil {
		t.Fatal("StoreConfig.Validate should reject a nil Client")
	}
	var typedNil *sdkredis.Client
	for _, config := range []redis.StoreConfig{config, {Client: typedNil}} {
		if _, err := redis.NewStore(t.Context(), config); err == nil || !strings.Contains(err.Error(), "client") {
			t.Fatalf("NewStore() with client %#v = %v, want an error that names it", config.Client, err)
		}
	}
}

func TestNewStoreRejectsNegativeTTL(t *testing.T) {
	_, err := redis.NewStore(t.Context(), redis.StoreConfig{
		Client:    stubClient(),
		ScanNodes: noEnumeration,
		TTL:       -1 * time.Second,
	})
	if err == nil {
		t.Fatal("NewStore() accepted a negative TTL, want an error")
	}
}
