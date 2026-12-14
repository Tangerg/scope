package repoarch

import (
	"go/ast"
	"go/token"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A native precomputed-vector provider stores vectors its caller already
// encoded, so it never depends on an encoding service.
func TestNativeVectorStoreHasNoEmbeddingDriver(t *testing.T) {
	root := filepath.Join(repositoryRoot(t), "vectorstores")
	walkProductionGoFiles(t, root, func(path string, _ *token.FileSet, file *ast.File) {
		for _, im := range file.Imports {
			v, err := strconv.Unquote(im.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasSuffix(v, "/core/embeddingclient") || strings.HasPrefix(v, "github.com/Tangerg/scope/models/") {
				t.Errorf("%s: native store imports encoding service %s", path, v)
			}
		}
	})
}

// The vector store catalog in vectorstores/README.md is generated from the
// exported operations; a hand edit or a new operation must regenerate it.
func TestVectorStoreCatalogIsCurrent(t *testing.T) {
	t.Parallel()
	command := exec.CommandContext(t.Context(), "go", "run", "./cmd/vectorstorematrix", "-check", "-root", repositoryRoot(t))
	command.Dir = filepath.Join(repositoryRoot(t), "dev", "repoarch")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("%v\n%s", err, output)
	}
}
