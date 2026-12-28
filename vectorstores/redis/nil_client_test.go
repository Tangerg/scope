package redis

import (
	"strings"
	"testing"

	sdkredis "github.com/redis/go-redis/v9"
)

type nilClient struct{ sdkredis.UniversalClient }

func TestConfigRejectsTypedNilClient(t *testing.T) {
	var client *nilClient
	if err := (StoreConfig{Client: client}).Validate(); err == nil || !strings.Contains(err.Error(), "Client") {
		t.Fatalf("Validate() with a typed nil client = %v, want an error that names Client", err)
	}
}
