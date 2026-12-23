package repoarch

import (
	"go/ast"
	"go/token"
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
