package repoarch

import (
	"go/ast"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A strategy package's Compile is its only program constructor; NewDispatcher
// is legal only in packages without one.
func TestAgentProgramsHaveOneConstructionBoundary(t *testing.T) {
	t.Parallel()
	strategyPackages := make(map[string]bool)
	dispatchers := make(map[string][]token.Position)
	walkProductionGoFiles(t, filepath.Join(repositoryRoot(t), "agent"), func(path string, fset *token.FileSet, file *ast.File) {
		pkg := filepath.Dir(path)
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Recv != nil {
				continue
			}
			switch function.Name.Name {
			case "Compile":
				strategyPackages[pkg] = true
			case "NewDispatcher":
				dispatchers[pkg] = append(dispatchers[pkg], fset.Position(function.Pos()))
			}
		}
	})
	for pkg, positions := range dispatchers {
		if strategyPackages[pkg] {
			for _, position := range positions {
				t.Errorf("%s: strategy programs must use their Compile entry point", position)
			}
		}
	}
}

func TestAgentKernelDependencyDirection(t *testing.T) {
	t.Parallel()
	const kernel = repositoryModulePrefix + "/agent/run"
	walkProductionGoFiles(t, filepath.Join(repositoryRoot(t), "agent", "run"), func(path string, fset *token.FileSet, file *ast.File) {
		for _, specification := range file.Imports {
			importPath, err := strconv.Unquote(specification.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			shared := slices.Contains([]string{"enum", "jsonwire"}, strings.TrimPrefix(importPath, repositoryModulePrefix+"/agent/internal/"))
			if strings.HasPrefix(importPath, repositoryModulePrefix+"/agent/") && importPath != kernel && !strings.HasPrefix(importPath, kernel+"/") && !shared {
				t.Errorf("%s: the runtime kernel cannot depend on a strategy: %s", fset.Position(specification.Pos()), importPath)
			}
		}
	})
}

// A rename that leaves a receiver behind compiles, and so does a parameter that
// hides an import, so only this guard keeps both naming rules.
func TestAgentReceiversAndParametersAreNamedByRule(t *testing.T) {
	t.Parallel()
	walkGoFiles(t, filepath.Join(repositoryRoot(t), "agent"), false, func(path string, fset *token.FileSet, file *ast.File) {
		imported := importNamesWhere(t, path, file, func(string) bool { return true })
		ast.Inspect(file, func(node ast.Node) bool {
			switch node := node.(type) {
			case *ast.FuncDecl:
				if node.Recv == nil || len(node.Recv.List[0].Names) == 0 {
					return true
				}
				receiver, owner := node.Recv.List[0].Names[0], receiverTypeName(node.Recv.List[0].Type)
				if want := strings.ToLower(owner[:1]); receiver.Name != want {
					t.Errorf("%s: receiver %s of %s must be named %s", fset.Position(receiver.Pos()), receiver.Name, owner, want)
				}
			case *ast.FuncType:
				for _, field := range node.Params.List {
					for _, name := range field.Names {
						if _, shadowed := imported[name.Name]; shadowed {
							t.Errorf("%s: parameter %s hides an imported package", fset.Position(name.Pos()), name.Name)
						}
					}
				}
			}
			return true
		})
	})
}
