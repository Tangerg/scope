package run

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strconv"
	"testing"
)

// A failure code is a wire value: every package-level classification declares
// its literal once, and no two classifications share one.
func TestFailureCodesAreDeclaredOnce(t *testing.T) {
	declared := make(map[string]string)
	for _, path := range frameworkProductionGoFiles(t) {
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range file.Decls {
			group, ok := declaration.(*ast.GenDecl)
			if !ok || group.Tok != token.VAR {
				continue
			}
			for _, spec := range group.Specs {
				value := spec.(*ast.ValueSpec)
				for index, name := range value.Names {
					if index >= len(value.Values) {
						continue
					}
					call, ok := value.Values[index].(*ast.CallExpr)
					if !ok {
						continue
					}
					if constructor, named := call.Fun.(*ast.Ident); !named || constructor.Name != "NewFailureClassification" {
						continue
					}
					literal, ok := call.Args[1].(*ast.BasicLit)
					if !ok {
						t.Fatalf("%s: %s must declare its wire value", path, name.Name)
					}
					wire, err := strconv.Unquote(literal.Value)
					if err != nil {
						t.Fatal(err)
					}
					if owner, duplicate := declared[wire]; duplicate {
						t.Errorf("failure code %q is declared by both %s and %s", wire, owner, name.Name)
					}
					declared[wire] = name.Name
				}
			}
		}
	}
	if len(declared) == 0 {
		t.Fatal("no failure classifications were found")
	}
}

func TestFailureConstructionUsesDeclaredVocabulary(t *testing.T) {
	for _, path := range frameworkProductionGoFiles(t) {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		// Package-level declarations are the vocabulary; every construction
		// inside a function must name one of them.
		for _, declaration := range file.Decls {
			if body, ok := declaration.(*ast.FuncDecl); ok {
				inspectFailureConstruction(t, fset, file, body)
			}
		}
	}
}

func inspectFailureConstruction(t *testing.T, fset *token.FileSet, file *ast.File, body *ast.FuncDecl) {
	t.Helper()
	ast.Inspect(body, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return true
		}
		var name string
		switch function := call.Fun.(type) {
		case *ast.Ident:
			name = function.Name
		case *ast.SelectorExpr:
			name = function.Sel.Name
		}
		index := -1
		switch name {
		case "NewFailure", "NewFailureClassification", "recordFailure":
			index = 1
		case "fail":
			for _, declaration := range file.Decls {
				function, ok := declaration.(*ast.FuncDecl)
				if !ok || function.Name.Name != name {
					continue
				}
				parameterIndex := 0
				for _, field := range function.Type.Params.List {
					for _, parameter := range field.Names {
						if parameter.Name == "code" {
							index = parameterIndex
						}
						parameterIndex++
					}
				}
			}
		}
		if index < 0 || len(call.Args) <= index {
			return true
		}
		if _, literal := call.Args[index].(*ast.BasicLit); literal {
			t.Errorf("%s: failure codes must use the owning package's declared vocabulary", fset.Position(call.Pos()))
		}
		return true
	})
}
