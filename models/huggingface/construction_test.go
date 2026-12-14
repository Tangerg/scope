package huggingface_test

import (
	"testing"

	"github.com/Tangerg/scope/models/huggingface"
)

func TestProviderIdentifierIsPresent(t *testing.T) {
	if huggingface.Provider == "" {
		t.Fatal("Provider is empty")
	}
}
