package repoarch

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func coreModalityImports(t *testing.T) map[string]struct{} {
	t.Helper()
	root := filepath.Join(repositoryRoot(t), "core")
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	imports := make(map[string]struct{})
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "internal" || entry.Name() == "chat" {
			continue
		}
		for _, file := range parseImmediateProductionFiles(t, filepath.Join(root, entry.Name())) {
			if publishesModelInterface(file) {
				imports[repositoryModulePrefix+"/core/"+entry.Name()] = struct{}{}
				break
			}
		}
	}
	if len(imports) == 0 {
		t.Fatal("found no core modality Model interfaces")
	}
	return imports
}

func publishesModelInterface(file *ast.File) bool {
	for _, declaration := range file.Decls {
		general, ok := declaration.(*ast.GenDecl)
		if !ok || general.Tok != token.TYPE {
			continue
		}
		for _, specification := range general.Specs {
			typeSpec := specification.(*ast.TypeSpec)
			if typeSpec.Name.Name == "Model" {
				_, isInterface := typeSpec.Type.(*ast.InterfaceType)
				return isInterface
			}
		}
	}
	return false
}

func TestProviderExtensionKeysAreSemanticAndNamespaced(t *testing.T) {
	t.Parallel()

	constants := extensionKeyConstants{}
	walkProductionGoFiles(t, modelsRoot(t), func(path string, _ *token.FileSet, file *ast.File) {
		constants.collect(path, file)
	})
	walkProductionGoFiles(t, modelsRoot(t), func(path string, fset *token.FileSet, file *ast.File) {
		prefix := extensionProvider(path) + "/"
		for _, declaration := range file.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.CONST {
				continue
			}
			for _, specification := range general.Specs {
				checkExtensionValueSpec(t, fset, path, prefix, specification.(*ast.ValueSpec), constants)
			}
		}
	})
}

func checkExtensionValueSpec(
	t *testing.T,
	fset *token.FileSet,
	relative string,
	prefix string,
	values *ast.ValueSpec,
	constants extensionKeyConstants,
) {
	t.Helper()
	for index, name := range values.Names {
		if name.Name == "OptionsKey" {
			t.Errorf("%s:%d use a modality-specific RequestExtensionKey name instead of OptionsKey", relative, fset.Position(name.Pos()).Line)
			continue
		}
		if !strings.HasSuffix(name.Name, "ExtensionKey") || index >= len(values.Values) {
			continue
		}
		resolved, err := constants.resolve(filepath.Dir(relative), name.Name, make(map[string]bool))
		if err != nil || resolved.Kind() != constant.String {
			t.Errorf("%s:%d %s must resolve to a string constant: %v", relative, fset.Position(name.Pos()).Line, name.Name, err)
			continue
		}
		value := constant.StringVal(resolved)
		if !strings.HasPrefix(value, prefix) {
			t.Errorf("%s:%d %s = %q, want prefix %q", relative, fset.Position(name.Pos()).Line, name.Name, value, prefix)
		}
		if strings.HasSuffix(value, "/options") {
			t.Errorf("%s:%d %s = %q is ambiguous; name the request modality", relative, fset.Position(name.Pos()).Line, name.Name, value)
		}
	}
}

type extensionKeyConstant struct {
	expression ast.Expr
	imports    map[string]string
}

// A derived key must satisfy the same invariant as a literal. Resolution follows
// its declared owner, including protocol constants imported by provider leaves.
type extensionKeyConstants map[string]map[string]extensionKeyConstant

func (e extensionKeyConstants) collect(path string, file *ast.File) {
	directory := filepath.Dir(path)
	if e[directory] == nil {
		e[directory] = make(map[string]extensionKeyConstant)
	}
	imports := make(map[string]string)
	for _, imported := range file.Imports {
		path, err := strconv.Unquote(imported.Path.Value)
		if err != nil {
			continue
		}
		alias := filepath.Base(path)
		if imported.Name != nil {
			alias = imported.Name.Name
		}
		imports[alias] = path
	}
	for _, declaration := range file.Decls {
		general, ok := declaration.(*ast.GenDecl)
		if !ok || general.Tok != token.CONST {
			continue
		}
		for _, specification := range general.Specs {
			values := specification.(*ast.ValueSpec)
			for index, name := range values.Names {
				if index < len(values.Values) {
					e[directory][name.Name] = extensionKeyConstant{expression: values.Values[index], imports: imports}
				}
			}
		}
	}
}

func (e extensionKeyConstants) resolve(directory, name string, active map[string]bool) (constant.Value, error) {
	identity := directory + "/" + name
	definition, found := e[directory][name]
	if !found || active[identity] {
		return constant.MakeUnknown(), fmt.Errorf("unresolved or cyclic constant %s", identity)
	}
	active[identity] = true
	defer delete(active, identity)
	return e.evaluate(directory, definition.imports, definition.expression, active)
}

func (e extensionKeyConstants) evaluate(directory string, imports map[string]string, expression ast.Expr, active map[string]bool) (constant.Value, error) {
	switch value := expression.(type) {
	case *ast.BasicLit:
		return constant.MakeFromLiteral(value.Value, value.Kind, 0), nil
	case *ast.ParenExpr:
		return e.evaluate(directory, imports, value.X, active)
	case *ast.Ident:
		return e.resolve(directory, value.Name, active)
	case *ast.SelectorExpr:
		qualifier, ok := value.X.(*ast.Ident)
		if ok {
			if path, found := strings.CutPrefix(imports[qualifier.Name], modelsImportPrefix); found {
				return e.resolve(filepath.FromSlash(path), value.Sel.Name, active)
			}
		}
	case *ast.BinaryExpr:
		left, err := e.evaluate(directory, imports, value.X, active)
		if err != nil {
			return constant.MakeUnknown(), err
		}
		right, err := e.evaluate(directory, imports, value.Y, active)
		if err != nil {
			return constant.MakeUnknown(), err
		}
		if value.Op == token.ADD && left.Kind() == constant.String && right.Kind() == constant.String {
			return constant.BinaryOp(left, value.Op, right), nil
		}
	}
	return constant.MakeUnknown(), fmt.Errorf("unsupported extension-key expression %T", expression)
}

func extensionProvider(relative string) string {
	parts := strings.Split(relative, "/")
	if len(parts) >= 3 && parts[0] == "protocol" {
		return parts[1]
	}
	if len(parts) >= 3 && parts[1] != "internal" {
		return parts[1]
	}
	return parts[0]
}

func TestModalityOptionsUseValueSemantics(t *testing.T) {
	t.Parallel()

	modalities := coreModalityImports(t)
	walkProductionGoFiles(t, modelsRoot(t), func(path string, fset *token.FileSet, file *ast.File) {
		aliases := importNamesWhere(t, path, file, func(importPath string) bool {
			_, found := modalities[importPath]
			return found
		})
		if len(aliases) == 0 {
			return
		}
		ast.Inspect(file, func(node ast.Node) bool {
			pointer, ok := node.(*ast.StarExpr)
			if !ok {
				return true
			}
			selector, ok := pointer.X.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "Options" {
				return true
			}
			qualifier, ok := selector.X.(*ast.Ident)
			if !ok {
				return true
			}
			if _, target := aliases[qualifier.Name]; target {
				t.Errorf("%s:%d modality Options must use value semantics", path, fset.Position(pointer.Pos()).Line)
			}
			return true
		})
	})
}

func modelsRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join(repositoryRoot(t), "models")
}
