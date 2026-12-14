// Package arch holds architecture-fitness tests for the core package family.
package arch

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Tangerg/scope/core/chat"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/image"
	"github.com/Tangerg/scope/core/moderation"
	"github.com/Tangerg/scope/core/rerank"
	"github.com/Tangerg/scope/core/speech"
	"github.com/Tangerg/scope/core/transcription"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

// Every exported vector store interface is a capability a store may implement
// alone, so each declares exactly one method.
func TestVectorStoreCapabilitiesRemainSmall(t *testing.T) {
	for _, parsed := range parsePackageFiles(t, "vectorstore") {
		for name, capability := range exportedInterfaces(parsed.file) {
			if len(capability.Methods.List) != 1 {
				t.Errorf("%s: core/vectorstore interface %s must declare exactly one method", parsed.path, name)
			}
		}
	}
}

// modalitiesWithOwnProtocolErrors names the only modality allowed to extend the
// shared error vocabulary, because its wire additionally models tool calls,
// parts, and usage. Every other modality is bound to the exact triple by
// default; exempting a new one requires naming it here.
var modalitiesWithOwnProtocolErrors = map[string]bool{"chat": true}

// A modality SPI is one call: Model.Call, plus Streamer.Stream where the
// modality streams. Anything else a provider offers is an optional capability
// discovered by type assertion, never a wider required interface.
func TestModalitySPIsRemainMinimal(t *testing.T) {
	want := map[string]string{"Model": "Call", "Streamer": "Stream"}
	for _, packageName := range modalityPackages(t) {
		for _, parsed := range parsePackageFiles(t, packageName) {
			for name, spi := range exportedInterfaces(parsed.file) {
				method, isSPI := want[name]
				if !isSPI {
					continue
				}
				methods := spi.Methods.List
				if len(methods) != 1 || len(methods[0].Names) != 1 || methods[0].Names[0].Name != method {
					t.Errorf("core/%s.%s must declare only %s", packageName, name, method)
				}
			}
		}
	}
}

func TestModalityErrorVocabularyRemainsUnified(t *testing.T) {
	shared := []string{"ErrInvalidOptions", "ErrInvalidRequest", "ErrInvalidResponse"}
	for _, packageName := range modalityPackages(t) {
		t.Run(packageName, func(t *testing.T) {
			got := exportedErrorSentinelNames(t, packageName)
			if modalitiesWithOwnProtocolErrors[packageName] {
				for _, name := range shared {
					if !slices.Contains(got, name) {
						t.Errorf("core/%s exported error sentinels = %v, missing %s", packageName, got, name)
					}
				}
				return
			}
			if !slices.Equal(got, shared) {
				t.Fatalf("core/%s exported error sentinels = %v, want exactly %v", packageName, got, shared)
			}
		})
	}
}

func TestModalityCreationTimestampsUseOneRepresentation(t *testing.T) {
	metadataTypes := map[string]reflect.Type{
		"chat":          reflect.TypeFor[chat.ResponseMetadata](),
		"embedding":     reflect.TypeFor[embedding.ResponseMetadata](),
		"image":         reflect.TypeFor[image.ResponseMetadata](),
		"moderation":    reflect.TypeFor[moderation.ResponseMetadata](),
		"rerank":        reflect.TypeFor[rerank.ResponseMetadata](),
		"speech":        reflect.TypeFor[speech.ResponseMetadata](),
		"transcription": reflect.TypeFor[transcription.ResponseMetadata](),
	}
	for packageName, typ := range metadataTypes {
		field, exists := typ.FieldByName("CreatedAt")
		if !exists {
			continue
		}
		if field.Type != reflect.TypeFor[time.Time]() || field.Tag.Get("json") != "created_at,omitzero" {
			t.Errorf("core/%s ResponseMetadata.CreatedAt = (%v, %q), want time.Time with created_at,omitzero", packageName, field.Type, field.Tag.Get("json"))
		}
	}
}

func modalityPackages(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(coreRoot(t))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "internal" {
			continue
		}
		if publishesModelSPI(t, entry.Name()) {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names
}

func publishesModelSPI(t *testing.T, packagePath string) bool {
	t.Helper()
	for _, parsed := range parsePackageFiles(t, packagePath) {
		if _, found := exportedInterfaces(parsed.file)["Model"]; found {
			return true
		}
	}
	return false
}

func exportedInterfaces(file *ast.File) map[string]*ast.InterfaceType {
	interfaces := make(map[string]*ast.InterfaceType)
	for _, declaration := range file.Decls {
		general, ok := declaration.(*ast.GenDecl)
		if !ok || general.Tok != token.TYPE {
			continue
		}
		for _, specification := range general.Specs {
			typeSpec := specification.(*ast.TypeSpec)
			if spi, ok := typeSpec.Type.(*ast.InterfaceType); ok && typeSpec.Name.IsExported() {
				interfaces[typeSpec.Name.Name] = spi
			}
		}
	}
	return interfaces
}

func exportedErrorSentinelNames(t *testing.T, packageName string) []string {
	t.Helper()
	var names []string
	for _, parsed := range parsePackageFiles(t, packageName) {
		for _, declaration := range parsed.file.Decls {
			general, ok := declaration.(*ast.GenDecl)
			if !ok || general.Tok != token.VAR {
				continue
			}
			for _, specification := range general.Specs {
				for _, name := range specificationNames(specification) {
					if ast.IsExported(name) && strings.HasPrefix(name, "Err") {
						names = append(names, name)
					}
				}
			}
		}
	}
	slices.Sort(names)
	return names
}

func TestFilterPublicFacadeKeepsFrontendInternalsPrivate(t *testing.T) {
	for _, typ := range []reflect.Type{
		reflect.TypeFor[filter.Ident](),
		reflect.TypeFor[filter.Literal](),
		reflect.TypeFor[filter.ListLiteral](),
		reflect.TypeFor[filter.UnaryExpr](),
		reflect.TypeFor[filter.BinaryExpr](),
		reflect.TypeFor[filter.IndexExpr](),
	} {
		for field := range typ.Fields() {
			if containsInternalType(field.Type) {
				t.Errorf("public filter node %v field %s exposes internal type %v", typ, field.Name, field.Type)
			}
		}
	}
}

func containsInternalType(typ reflect.Type) bool {
	for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice || typ.Kind() == reflect.Array {
		typ = typ.Elem()
	}
	return strings.Contains(typ.PkgPath(), "/internal/")
}

type parsedGoFile struct {
	path string
	file *ast.File
}

func parsePackageFiles(t *testing.T, packagePath string) []parsedGoFile {
	t.Helper()
	root := filepath.Join(coreRoot(t), packagePath)
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	files := make([]parsedGoFile, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".go") || strings.HasSuffix(entry.Name(), "_test.go") {
			continue
		}
		path := filepath.Join(root, entry.Name())
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}
		files = append(files, parsedGoFile{path: path, file: file})
	}
	return files
}

func specificationNames(specification ast.Spec) []string {
	switch specification := specification.(type) {
	case *ast.TypeSpec:
		return []string{specification.Name.Name}
	case *ast.ValueSpec:
		names := make([]string, len(specification.Names))
		for index := range specification.Names {
			names[index] = specification.Names[index].Name
		}
		return names
	default:
		return nil
	}
}

func productionGoFiles(t *testing.T) []string {
	t.Helper()
	root := coreRoot(t)
	var files []string
	walkErr := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if name == "vendor" || (strings.HasPrefix(name, ".") && path != root) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files = append(files, path)
		return nil
	})
	if walkErr != nil {
		t.Fatalf("walk core: %v", walkErr)
	}
	return files
}

func coreRoot(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve architecture test path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(filename), "..", ".."))
}
