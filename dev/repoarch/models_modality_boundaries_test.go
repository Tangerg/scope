package repoarch

import (
	"fmt"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var validatedModalityImports = map[string]struct{}{
	"github.com/Tangerg/scope/core/embedding":     {},
	"github.com/Tangerg/scope/core/image":         {},
	"github.com/Tangerg/scope/core/moderation":    {},
	"github.com/Tangerg/scope/core/rerank":        {},
	"github.com/Tangerg/scope/core/speech":        {},
	"github.com/Tangerg/scope/core/transcription": {},
}

func TestValidatedNonChatModalityImportsCoverEveryCoreModelSPI(t *testing.T) {
	t.Parallel()

	coreRoot := filepath.Join(repositoryRoot(t), "core")
	entries, err := os.ReadDir(coreRoot)
	if err != nil {
		t.Fatal(err)
	}
	want := make([]string, 0, len(validatedModalityImports))
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "internal" || entry.Name() == "chat" {
			continue
		}
		for _, file := range parseImmediateProductionFiles(t, filepath.Join(coreRoot, entry.Name())) {
			if publishesModelInterface(file) {
				want = append(want, "github.com/Tangerg/scope/core/"+entry.Name())
				break
			}
		}
	}
	slices.Sort(want)
	got := slices.Sorted(maps.Keys(validatedModalityImports))
	if !slices.Equal(got, want) {
		t.Fatalf("validated modality imports = %v, Core Model SPI imports = %v", got, want)
	}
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

// Delegation to another Call or Stream is allowed because that method is
// checked on its own; a free function is not, so it cannot stand in.
func TestModalityModelBoundariesValidateRequests(t *testing.T) {
	t.Parallel()

	walkProductionGoFiles(t, modelsRoot(t), func(path string, fset *token.FileSet, file *ast.File) {
		aliases := modalityImportAliases(t, path, file)
		if len(aliases) == 0 {
			return
		}
		for _, declaration := range file.Decls {
			function, ok := declaration.(*ast.FuncDecl)
			if !ok || function.Recv == nil || function.Body == nil || (function.Name.Name != "Call" && function.Name.Name != "Stream") {
				continue
			}
			requestName, ok := coreRequestParameter(function, aliases)
			if !ok {
				continue
			}
			if !validatesFirst(function.Body, requestName) {
				t.Errorf("%s:%d %s must reject an invalid %s before using it", path, fset.Position(function.Pos()).Line, function.Name.Name, requestName)
			}
		}
	})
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

	walkProductionGoFiles(t, modelsRoot(t), func(path string, fset *token.FileSet, file *ast.File) {
		aliases := modalityImportAliases(t, path, file)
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

func TestModelsCloneOwnedDefaultOptions(t *testing.T) {
	t.Parallel()

	walkProductionGoFiles(t, modelsRoot(t), func(path string, fset *token.FileSet, file *ast.File) {
		if len(modalityImportAliases(t, path, file)) == 0 {
			return
		}
		ast.Inspect(file, func(node ast.Node) bool {
			field, ok := node.(*ast.KeyValueExpr)
			if !ok {
				return true
			}
			name, ok := field.Key.(*ast.Ident)
			if !ok || name.Name != "defaultOptions" {
				return true
			}
			call, ok := field.Value.(*ast.CallExpr)
			if !ok {
				t.Errorf("%s:%d owned defaultOptions must be cloned", path, fset.Position(field.Value.Pos()).Line)
				return true
			}
			selector, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || selector.Sel.Name != "Clone" || len(call.Args) != 0 {
				t.Errorf("%s:%d owned defaultOptions must be assigned from Clone()", path, fset.Position(field.Value.Pos()).Line)
			}
			return true
		})
	})
}

func modelsRoot(t *testing.T) string {
	t.Helper()
	return filepath.Join(repositoryRoot(t), "models")
}

func modalityImportAliases(t *testing.T, path string, file *ast.File) map[string]struct{} {
	t.Helper()
	return importNamesWhere(t, path, file, func(importPath string) bool {
		_, validated := validatedModalityImports[importPath]
		return validated
	})
}

func coreRequestParameter(function *ast.FuncDecl, aliases map[string]struct{}) (string, bool) {
	for _, field := range function.Type.Params.List {
		pointer, ok := field.Type.(*ast.StarExpr)
		if !ok {
			continue
		}
		selector, ok := pointer.X.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "Request" {
			continue
		}
		qualifier, ok := selector.X.(*ast.Ident)
		if !ok {
			continue
		}
		if _, target := aliases[qualifier.Name]; !target || len(field.Names) != 1 {
			continue
		}
		return field.Names[0].Name, true
	}
	return "", false
}

// validatesFirst reports whether the first statement of body that uses the
// request either rejects an invalid one, as in
//
//	if err := request.Validate(); err != nil { return ... }
//
// or hands it to another Call or Stream, which this test checks on its own. A
// streaming method that returns a closure is judged by the closure's body. A
// Validate whose result is ignored, or that runs after the request was used,
// does not count.
func validatesFirst(body *ast.BlockStmt, requestName string) bool {
	for _, statement := range body.List {
		if !usesIdentifier(statement, requestName) {
			continue
		}
		if closure, ok := returnedClosure(statement); ok {
			return validatesFirst(closure.Body, requestName)
		}
		return rejectsInvalidRequest(statement, requestName) || delegatesRequest(statement, requestName)
	}
	return false
}

func usesIdentifier(node ast.Node, name string) bool {
	used := false
	ast.Inspect(node, func(node ast.Node) bool {
		if identifier, ok := node.(*ast.Ident); ok && identifier.Name == name {
			used = true
		}
		return !used
	})
	return used
}

func returnedClosure(statement ast.Stmt) (*ast.FuncLit, bool) {
	ret, ok := statement.(*ast.ReturnStmt)
	if !ok || len(ret.Results) != 1 {
		return nil, false
	}
	closure, ok := ret.Results[0].(*ast.FuncLit)
	return closure, ok
}

// rejectsInvalidRequest matches `if err := request.Validate(); err != nil`
// whose body ends by returning.
func rejectsInvalidRequest(statement ast.Stmt, requestName string) bool {
	branch, ok := statement.(*ast.IfStmt)
	if !ok || len(branch.Body.List) == 0 {
		return false
	}
	assignment, ok := branch.Init.(*ast.AssignStmt)
	if !ok || len(assignment.Lhs) != 1 || len(assignment.Rhs) != 1 || !isMethodCall(assignment.Rhs[0], requestName, "Validate") {
		return false
	}
	result, ok := assignment.Lhs[0].(*ast.Ident)
	if !ok {
		return false
	}
	condition, ok := branch.Cond.(*ast.BinaryExpr)
	if !ok || condition.Op != token.NEQ || !isIdentifier(condition.X, result.Name) || !isIdentifier(condition.Y, "nil") {
		return false
	}
	_, returns := branch.Body.List[len(branch.Body.List)-1].(*ast.ReturnStmt)
	return returns
}

// delegatesRequest matches a statement that passes the request to another
// Call or Stream, directly or as an argument such as speech.Collect's stream.
func delegatesRequest(statement ast.Stmt, requestName string) bool {
	delegated := false
	ast.Inspect(statement, func(node ast.Node) bool {
		switch typed := node.(type) {
		case *ast.FuncLit:
			return false
		case *ast.CallExpr:
			selector, ok := typed.Fun.(*ast.SelectorExpr)
			if ok && (selector.Sel.Name == "Call" || selector.Sel.Name == "Stream") && slices.ContainsFunc(typed.Args, func(argument ast.Expr) bool { return isIdentifier(argument, requestName) }) {
				delegated = true
			}
		}
		return !delegated
	})
	return delegated
}

func isMethodCall(expression ast.Expr, receiver, method string) bool {
	call, ok := expression.(*ast.CallExpr)
	if !ok || len(call.Args) != 0 {
		return false
	}
	selector, ok := call.Fun.(*ast.SelectorExpr)
	return ok && selector.Sel.Name == method && isIdentifier(selector.X, receiver)
}

func isIdentifier(expression ast.Expr, name string) bool {
	identifier, ok := expression.(*ast.Ident)
	return ok && identifier.Name == name
}

func TestValidatesFirstRequiresACheckedValidateBeforeUse(t *testing.T) {
	for name, test := range map[string]struct {
		body string
		want bool
	}{
		"checked":             {`if err := req.Validate(); err != nil { return nil, err }; return m.send(ctx, req)`, true},
		"ignored result":      {`req.Validate(); return m.send(ctx, req)`, false},
		"discarded result":    {`_ = req.Validate(); return m.send(ctx, req)`, false},
		"validated after use": {`response, err := m.send(ctx, req); if err := req.Validate(); err != nil { return nil, err }; return response, err`, false},
		"no return":           {`if err := req.Validate(); err != nil { log(err) }; return m.send(ctx, req)`, false},
		"method delegate":     {`return m.inner.Call(ctx, req)`, true},
		"nested delegate":     {`return collect(m.Stream(ctx, req))`, true},
		"free function":       {`return invoke(ctx, req)`, false},
		"checked closure":     {`return func(yield func(int, error) bool) { if err := req.Validate(); err != nil { yield(0, err); return }; m.send(ctx, req) }`, true},
		"unchecked closure":   {`return func(yield func(int, error) bool) { m.send(ctx, req) }`, false},
	} {
		t.Run(name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "model.go", "package p\n\nfunc (m *Model) Call(ctx Context, req *Request) (*Response, error) {\n"+test.body+"\n}\n", 0)
			if err != nil {
				t.Fatal(err)
			}
			body := file.Decls[0].(*ast.FuncDecl).Body
			if got := validatesFirst(body, "req"); got != test.want {
				t.Fatalf("validatesFirst = %t, want %t", got, test.want)
			}
		})
	}
}
