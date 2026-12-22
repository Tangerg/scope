package run

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// A failure code is a wire value. Every classification in this module is a
// package-level declaration that spells its code, and no two share one.
func TestFailureCodesAreDeclaredOnce(t *testing.T) {
	declared := make(map[string]token.Position)
	files := token.NewFileSet()
	err := filepath.WalkDir("..", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		file, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			return err
		}
		for _, declaration := range file.Decls {
			function, local := declaration.(*ast.FuncDecl)
			if local && function.Name.Name == "NewClassifiedError" {
				continue
			}
			ast.Inspect(declaration, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok || !declaresFailure(call.Fun) {
					return true
				}
				position := files.Position(call.Pos())
				if local {
					t.Errorf("%s: a classification is declared inside %s", position, function.Name.Name)
					return true
				}
				literal, ok := call.Args[1].(*ast.BasicLit)
				if !ok {
					t.Errorf("%s: a classification must spell its code", position)
					return true
				}
				code, err := strconv.Unquote(literal.Value)
				if err != nil {
					t.Fatal(err)
				}
				if owner, duplicate := declared[code]; duplicate {
					t.Errorf("%s: failure code %q is already declared at %s", position, code, owner)
				}
				declared[code] = position
				return true
			})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(declared) == 0 {
		t.Fatal("no failure classifications were found")
	}
}

func declaresFailure(function ast.Expr) bool {
	if selector, qualified := function.(*ast.SelectorExpr); qualified {
		function = selector.Sel
	}
	name, ok := function.(*ast.Ident)
	return ok && (name.Name == "NewFailureClassification" || name.Name == "NewClassifiedError")
}
