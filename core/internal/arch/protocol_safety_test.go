package arch

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/decision"
	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

func TestWireDTOFieldsExcludeArbitraryRuntimeValues(t *testing.T) {
	t.Parallel()

	for _, wire := range wireStructs(t) {
		for _, field := range wire.structure.Fields.List {
			if wireFieldIgnored(field) || !containsArbitraryRuntimeValue(field.Type) {
				continue
			}
			for _, name := range field.Names {
				if ast.IsExported(name.Name) {
					t.Errorf("%s.%s contains any/interface{}; encode provider extensions as metadata.Map at the adapter boundary", wire, name.Name)
				}
			}
		}
	}
}

func TestWireDTOPointersHaveExplicitPresenceSemantics(t *testing.T) {
	t.Parallel()

	// Discover required fields from the declarations, but test their behavior.
	// A syntactic nil check may never run, and a nested validator may own it.
	type example interface{ Validate() error }
	examples := make(map[string]reflect.Value)
	for _, valid := range []example{
		&chat.Response{Output: &chat.Output{FinishReason: chat.FinishReasonStop}},
		&decision.ScoreAnswer{Value: new(0.0)},
		&vectorstore.Record{Document: &document.Document{ID: "a", Text: "ok"}, Values: []float64{1}},
		&vectorstore.SearchResult{Document: &document.Document{ID: "a", Text: "ok"}, Score: 1},
	} {
		if err := valid.Validate(); err != nil {
			t.Fatalf("invalid %T example: %v", valid, err)
		}
		value := reflect.ValueOf(valid).Elem()
		typ := value.Type()
		pkg := strings.TrimPrefix(typ.PkgPath(), "github.com/Tangerg/scope/core/")
		examples[pkg+"."+typ.Name()] = value
	}

	for _, wire := range wireStructs(t) {
		for _, field := range wire.structure.Fields.List {
			if _, pointer := field.Type.(*ast.StarExpr); !pointer || field.Tag == nil {
				continue
			}
			tag, err := strconv.Unquote(field.Tag.Value)
			if err != nil {
				t.Fatal(err)
			}
			jsonTag := reflect.StructTag(tag).Get("json")
			if hasJSONTagOption(jsonTag, "omitempty") || hasJSONTagOption(jsonTag, "omitzero") {
				continue
			}
			for _, name := range field.Names {
				valid, ok := examples[wire.String()]
				if !ok {
					t.Errorf("%s.%s needs a valid example to exercise required pointer presence", wire, name.Name)
					continue
				}
				candidate := reflect.New(valid.Type())
				candidate.Elem().Set(valid)
				candidate.Elem().FieldByName(name.Name).SetZero()
				if candidate.Interface().(example).Validate() == nil {
					t.Errorf("%s.Validate accepted nil %s", wire, name.Name)
				}
			}
		}
	}
}

// wireStruct is an exported struct with JSON tags in a public Core package.
type wireStruct struct {
	packagePath string
	name        string
	structure   *ast.StructType
}

func (w wireStruct) String() string {
	return w.packagePath + "." + w.name
}

func wireStructs(t *testing.T) []wireStruct {
	t.Helper()
	root := coreRoot(t)
	public := publicPackages(t)
	fset := token.NewFileSet()
	var wires []wireStruct
	for _, filename := range productionGoFiles(t) {
		packagePath, err := filepath.Rel(root, filepath.Dir(filename))
		if err != nil {
			t.Fatal(err)
		}
		packagePath = filepath.ToSlash(packagePath)
		if !slices.Contains(public, packagePath) {
			continue
		}
		file, err := parser.ParseFile(fset, filename, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, declaration := range file.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.TYPE {
				continue
			}
			for _, specification := range general.Specs {
				typeSpec := specification.(*ast.TypeSpec)
				structure, ok := typeSpec.Type.(*ast.StructType)
				if ok && ast.IsExported(typeSpec.Name.Name) && hasJSONTag(structure) {
					wires = append(wires, wireStruct{packagePath: packagePath, name: typeSpec.Name.Name, structure: structure})
				}
			}
		}
	}
	return wires
}

func hasJSONTagOption(tag, option string) bool {
	parts := strings.Split(tag, ",")
	return slices.Contains(parts[1:], option)
}

func wireFieldIgnored(field *ast.Field) bool {
	if field.Tag == nil {
		return false
	}
	tag, err := strconv.Unquote(field.Tag.Value)
	return err == nil && reflect.StructTag(tag).Get("json") == "-"
}

func hasJSONTag(structure *ast.StructType) bool {
	for _, field := range structure.Fields.List {
		if field.Tag == nil {
			continue
		}
		tag, err := strconv.Unquote(field.Tag.Value)
		if err == nil && reflect.StructTag(tag).Get("json") != "" {
			return true
		}
	}
	return false
}

func containsArbitraryRuntimeValue(expression ast.Expr) bool {
	found := false
	ast.Inspect(expression, func(node ast.Node) bool {
		switch typed := node.(type) {
		case *ast.Ident:
			if typed.Name == "any" {
				found = true
				return false
			}
		case *ast.InterfaceType:
			found = true
			return false
		}
		return !found
	})
	return found
}
