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
