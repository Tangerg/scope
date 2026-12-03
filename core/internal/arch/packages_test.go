package arch

import (
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// publicPackages discovers Core's importable packages from its production
// files. The exhaustive coverage inventory in scripts/check-coverage.sh is the
// one hand-maintained list of Core packages, so a new package is still an
// explicit decision without a second list to keep in step.
func publicPackages(t *testing.T) []string {
	t.Helper()
	root := coreRoot(t)
	seen := make(map[string]struct{})
	for _, path := range productionGoFiles(t) {
		rel, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			t.Fatalf("relative package path for %s: %v", path, err)
		}
		rel = filepath.ToSlash(rel)
		if rel == "." || strings.Contains("/"+rel+"/", "/internal/") {
			continue
		}
		seen[rel] = struct{}{}
	}
	return slices.Sorted(maps.Keys(seen))
}

func TestToolProtocolDoesNotDependOnChat(t *testing.T) {
	root := coreRoot(t)
	for _, filename := range productionGoFiles(t) {
		if filepath.Dir(filename) != filepath.Join(root, "tool") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), filename, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, dep := range file.Imports {
			if dep.Path.Value == `"github.com/Tangerg/scope/core/chat"` {
				t.Errorf("%s: tools must execute without a model protocol", filename)
			}
		}
	}
}
