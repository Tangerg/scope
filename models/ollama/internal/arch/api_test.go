package arch_test

import (
	"os"
	"strings"
	"testing"
)

func TestClientModuleDoesNotImportTheDaemonRepository(t *testing.T) {
	t.Parallel()
	module, err := os.ReadFile("../../go.mod")
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}
	if strings.Contains(string(module), "github.com/ollama/ollama") {
		t.Fatal("client adapter imports the Ollama daemon repository")
	}
}
