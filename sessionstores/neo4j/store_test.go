package neo4j_test

import (
	"strings"
	"testing"

	sdkneo4j "github.com/neo4j/neo4j-go-driver/v6/neo4j"

	"github.com/Tangerg/scope/sessionstores/neo4j"
)

func stubDriver() sdkneo4j.Driver {
	drv, _ := sdkneo4j.NewDriver("bolt://127.0.0.1:0", sdkneo4j.NoAuth())
	return drv
}

func TestNewStoreRequiresDriver(t *testing.T) {
	config := neo4j.StoreConfig{}
	if err := config.Validate(); err == nil {
		t.Fatal("StoreConfig.Validate should reject a nil Driver")
	}
	if _, err := neo4j.NewStore(t.Context(), config); err == nil || !strings.Contains(err.Error(), "driver") {
		t.Fatalf("NewStore() without a driver = %v, want an error that names it", err)
	}
}

func TestNewStoreRejectsBadLabel(t *testing.T) {
	_, err := neo4j.NewStore(t.Context(), neo4j.StoreConfig{
		Driver:      stubDriver(),
		AppendLabel: "Bad-Label",
	})
	if err == nil {
		t.Fatal("NewStore() accepted a label with a hyphen, want an error")
	}
}
