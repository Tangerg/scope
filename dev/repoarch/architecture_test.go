package repoarch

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
	"strconv"
	"strings"
	"testing"

	"golang.org/x/mod/modfile"
)

const repositoryModulePrefix = "github.com/Tangerg/scope"

type repositoryModule struct {
	path  string
	dir   string
	file  *modfile.File
	layer int
}

func (r repositoryModule) isCapabilityModule() bool {
	// Protocol and observability integrations adapt capabilities from outside.
	// New modules are capabilities unless they belong to an explicit exemption.
	if r.inIntegrationFamily() || r.dir == "examples" {
		return false
	}
	return !r.inProviderFamily()
}

// inIntegrationFamily owns the protocol and observability integration set. The
// otel module publishes per-target submodules (otel/agent, otel/eval, otel/rag)
// so a core-only consumer never inherits agent, eval, or rag; each decorates a
// capability from outside and therefore may import OpenTelemetry.
func (r repositoryModule) inIntegrationFamily() bool {
	return r.dir == "a2a" || r.dir == "a2a/managed" || r.dir == "mcp" || r.dir == "mcp/managed" || r.dir == "otel" || strings.HasPrefix(r.dir, "otel/")
}

// inProviderFamily owns the provider and dev family list shared by the capability
// and usage-example classifications.
func (r repositoryModule) inProviderFamily() bool {
	for _, family := range []string{"models/", "vectorstores/", "retrievers/", "sessionstores/", "tokenizers/", "tools/web/", "dev/"} {
		if strings.HasPrefix(r.dir, family) {
			return true
		}
	}
	return false
}

// requiresUsageExample exempts core, the examples module, and the
// conformance-tested provider and dev families; every other published module is a
// consumed capability that owns a runnable example.
func (r repositoryModule) requiresUsageExample() bool {
	if r.dir == "core" || r.dir == "examples" || isFoundationModule(r.dir) {
		return false
	}
	return !r.inProviderFamily()
}

type providerPackage struct {
	family     string
	relative   string
	dir        string
	importPath string
}

func TestWorkspaceCoversEveryProductModule(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	modules := discoverModules(t, root)

	data, err := os.ReadFile(filepath.Join(root, "go.work"))
	if err != nil {
		t.Fatal(err)
	}
	work, err := modfile.ParseWork("go.work", data, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(work.Replace) != 0 {
		t.Error("go.work must not contain replace directives")
	}

	workspaceDirs := make(map[string]struct{}, len(work.Use))
	for _, use := range work.Use {
		dir := cleanWorkspacePath(use.Path)
		if _, duplicate := workspaceDirs[dir]; duplicate {
			t.Errorf("go.work lists %q more than once", dir)
		}
		workspaceDirs[dir] = struct{}{}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(dir), "go.mod")); err != nil {
			t.Errorf("go.work entry %q has no readable go.mod: %v", dir, err)
		}
	}

	for _, module := range modules {
		if _, ok := workspaceDirs[module.dir]; !ok {
			t.Errorf("module %s (%s) is missing from go.work", module.path, module.dir)
		}
		if moduleVersion := goVersion(module.file.Go); moduleVersion == "" || moduleVersion != goVersion(work.Go) {
			t.Errorf("%s go version = %q; workspace = %q", module.path, moduleVersion, goVersion(work.Go))
		}
	}

	for dir := range workspaceDirs {
		if _, ok := moduleByDir(modules, dir); !ok {
			t.Errorf("go.work contains product module %q that repository discovery did not classify", dir)
		}
	}
}

func goVersion(directive *modfile.Go) string {
	if directive == nil {
		return ""
	}
	return directive.Version
}

func TestProductModulesStayOutOfInternalDirectories(t *testing.T) {
	t.Parallel()
	for _, module := range discoverModules(t, repositoryRoot(t)) {
		if containsPathSegment(module.dir, "internal") {
			t.Errorf("module %s lives under internal; internal packages may hide implementation, but must not form dependency islands", module.path)
		}
	}
}

func TestProductModuleGraphFollowsLayeredOwnership(t *testing.T) {
	t.Parallel()
	modules := discoverModules(t, repositoryRoot(t))
	graph := make(map[string][]string, len(modules))

	for _, module := range modules {
		if len(module.file.Replace) != 0 {
			t.Errorf("%s uses replace; every product module must resolve outside go.work", module.path)
		}
		for _, requirement := range module.file.Require {
			dependency := requirement.Mod.Path
			if !isRepositoryImport(dependency) {
				continue
			}
			dependencyModule, ok := modules[dependency]
			if !ok {
				t.Errorf("%s requires undiscovered product module %s", module.path, dependency)
				continue
			}
			graph[module.path] = append(graph[module.path], dependency)
			if !allowedRepositoryDependency(module, dependencyModule) {
				t.Errorf("layer %d module %s must not depend on layer %d module %s", module.layer, module.path, dependencyModule.layer, dependency)
			}
		}
	}

	assertAcyclic(t, graph, modules)
}

func TestProductModulesDeclareImportedRepositoryDependencies(t *testing.T) {
	t.Parallel()
	modules := discoverModules(t, repositoryRoot(t))
	forEachGoFile(t, func(path string, _ *token.FileSet, file *ast.File) {
		source, exists := moduleForDirectory(modules, filepath.ToSlash(filepath.Dir(path)))
		if !exists {
			return
		}
		for _, imported := range file.Imports {
			importPath := importPathOf(t, path, imported)
			if !isRepositoryImport(importPath) {
				continue
			}
			target, exists := moduleForDirectory(modules, strings.TrimPrefix(importPath, repositoryModulePrefix+"/"))
			if !exists {
				t.Errorf("%s imports %s without a repository module owner", path, importPath)
				continue
			}
			if target.path == source.path {
				continue
			}
			declared := slices.ContainsFunc(source.file.Require, func(requirement *modfile.Require) bool {
				return requirement.Mod.Path == target.path
			})
			if !declared {
				t.Errorf("%s imports %s without declaring module %s in %s/go.mod", path, importPath, target.path, source.dir)
			}
		}
	})
}

func TestCoreModulePreservesDependencyDirection(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	modules := discoverModules(t, root)
	core, ok := modules[repositoryModulePrefix+"/core"]
	if !ok {
		t.Fatal("core module was not discovered")
	}
	err := filepath.WalkDir(filepath.Join(root, "core"), func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imported := range file.Imports {
			importPath := importPathOf(t, path, imported)
			if !isRepositoryImport(importPath) || importPath == core.path || strings.HasPrefix(importPath, core.path+"/") {
				continue
			}
			target, owned := moduleForDirectory(modules, strings.TrimPrefix(importPath, repositoryModulePrefix+"/"))
			if !owned || !isFoundationModule(target.dir) {
				t.Errorf("%s imports higher module %s", filepath.ToSlash(path), importPath)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestETLFilesystemAdaptersStayOutsideRoot(t *testing.T) {
	t.Parallel()
	paths, err := filepath.Glob(filepath.Join(repositoryRoot(t), "etl", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imported := range file.Imports {
			if importPathOf(t, path, imported) == "os" {
				t.Errorf("%s imports os; filesystem lifecycles belong in ETL format adapters", path)
			}
		}
	}
}

func TestDomainCapabilityModulesDoNotOwnOpenTelemetry(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	for _, module := range discoverModules(t, root) {
		if module.isCapabilityModule() {
			assertNoOpenTelemetryImports(t, filepath.Join(root, module.dir))
		}
	}
}

// A library is configured only by the values its caller passes. A read of the
// process environment is a configuration source the Host cannot see in its
// Config, so the same Config would behave differently between deployments.
// Commands, examples and the modeltest helpers, whose API takes a *testing.T,
// run as programs or tests rather than inside a Host.
func TestLibrariesReadNoProcessEnvironment(t *testing.T) {
	t.Parallel()
	walkProductionGoFiles(t, repositoryRoot(t), func(path string, fset *token.FileSet, file *ast.File) {
		segments := strings.Split(path, "/")
		if slices.Contains(segments, "examples") || slices.Contains(segments, "cmd") ||
			slices.Contains([]string{"dev", "scripts"}, segments[0]) || strings.HasPrefix(path, "core/modeltest/") {
			return
		}
		osNames := importNamesWhere(t, path, file, func(importPath string) bool { return importPath == "os" })
		ast.Inspect(file, func(node ast.Node) bool {
			selector, ok := node.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			qualifier, ok := selector.X.(*ast.Ident)
			if !ok {
				return true
			}
			if _, imported := osNames[qualifier.Name]; imported && (selector.Sel.Name == "Getenv" || selector.Sel.Name == "LookupEnv") {
				t.Errorf("%s:%d reads the process environment with os.%s; take the value from Config", path, fset.Position(selector.Pos()).Line, selector.Sel.Name)
			}
			return true
		})
	})
}

// Scope's own wire vocabulary is persisted in logs and checkpoints and read by
// stores and hosts in other languages, so one spelling must hold for every
// member: snake_case. Provider, protocol and benchmark adapters (eval reads
// SWE-bench reports) mirror their peer's spelling instead, so the rule covers
// only the modules whose wire Scope alone defines.
func TestScopeWireMembersAreSnakeCase(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	for _, dir := range []string{"core", "agent", "rag", "etl", "skills"} {
		walkProductionGoFiles(t, filepath.Join(root, dir), func(path string, fset *token.FileSet, file *ast.File) {
			ast.Inspect(file, func(node ast.Node) bool {
				field, ok := node.(*ast.Field)
				if !ok || field.Tag == nil {
					return true
				}
				tag, err := strconv.Unquote(field.Tag.Value)
				if err != nil {
					t.Fatalf("%s/%s:%d: struct tag: %v", dir, path, fset.Position(field.Pos()).Line, err)
				}
				name, _, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ",")
				if name != strings.ToLower(name) {
					t.Errorf("%s/%s:%d declares JSON member %q; Scope wire members are snake_case", dir, path, fset.Position(field.Pos()).Line, name)
				}
				return true
			})
		})
	}
}

func TestNewModulesDefaultToCapabilityClassification(t *testing.T) {
	for _, test := range []struct {
		dir        string
		capability bool
	}{
		{dir: "newcapability", capability: true},
		{dir: "newcapability/adapter", capability: true},
		{dir: "etl/newformat", capability: true},
		{dir: "eval/newmeasurement", capability: true},
		{dir: "mcphelpers", capability: true},
		{dir: "models-extra/provider", capability: true},
		{dir: "a2a"},
		{dir: "mcp"},
		{dir: "otel"},
		{dir: "otel/agent"},
		{dir: "otel/eval"},
		{dir: "otel/rag"},
		{dir: "tools/skills", capability: true},
		{dir: "models/newprovider"},
		{dir: "vectorstores/newprovider"},
		{dir: "retrievers/newprovider"},
		{dir: "sessionstores/newprovider"},
		{dir: "tokenizers/newprovider"},
		{dir: "examples"},
		{dir: "dev/newcheck"},
	} {
		if got := (repositoryModule{dir: test.dir}).isCapabilityModule(); got != test.capability {
			t.Errorf("module %s classified as capability = %t, want %t", test.dir, got, test.capability)
		}
	}
}

func TestUsageExamplePolicyCoversConsumedModules(t *testing.T) {
	for _, test := range []struct {
		dir     string
		example bool
	}{
		{dir: "agent", example: true},
		{dir: "a2a", example: true},
		{dir: "mcp", example: true},
		{dir: "otel", example: true},
		{dir: "otel/agent", example: true},
		{dir: "otel/eval", example: true},
		{dir: "otel/rag", example: true},
		{dir: "tools/skills", example: true},
		{dir: "skills", example: true},
		{dir: "etl", example: true},
		{dir: "etl/html", example: true},
		{dir: "etl/pdf", example: true},
		{dir: "eval/trajectory", example: true},
		{dir: "core"},
		{dir: "examples"},
		{dir: "models/catalog"},
		{dir: "models/openai"},
		{dir: "vectorstores/qdrant"},
		{dir: "sessionstores/redis"},
		{dir: "tokenizers/tiktoken"},
		{dir: "dev/repoarch"},
	} {
		if got := (repositoryModule{dir: test.dir}).requiresUsageExample(); got != test.example {
			t.Errorf("module %s requires usage example = %t, want %t", test.dir, got, test.example)
		}
	}
}

func assertNoOpenTelemetryImports(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imported := range file.Imports {
			if strings.HasPrefix(importPathOf(t, path, imported), "go.opentelemetry.io/otel") {
				t.Errorf("%s imports OpenTelemetry; domain instrumentation belongs in the otel module", filepath.ToSlash(path))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRAGRootDoesNotImportAdapters(t *testing.T) {
	t.Parallel()
	paths, err := filepath.Glob(filepath.Join(repositoryRoot(t), "rag", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	forbidden := []string{
		repositoryModulePrefix + "/rag",
		repositoryModulePrefix + "/core/chat",
		repositoryModulePrefix + "/core/chatclient",
		repositoryModulePrefix + "/core/rerank",
		repositoryModulePrefix + "/core/tool",
		repositoryModulePrefix + "/core/vectorstore",
	}
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imported := range file.Imports {
			importPath := importPathOf(t, path, imported)
			for _, prefix := range forbidden {
				if importPath == prefix || strings.HasPrefix(importPath, prefix+"/") {
					t.Errorf("%s imports %s; adapter dependencies belong outside the RAG domain root", path, importPath)
				}
			}
		}
	}
}

func TestProviderFamiliesUseLeafModules(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	for _, family := range []string{"sessionstores", "models", "retrievers", "tokenizers", "vectorstores"} {
		assertImmediateProviderModules(t, root, family, map[string]struct{}{"internal": {}, "protocol": {}}, true)
	}
	assertImmediateProviderModules(t, root, "etl", map[string]struct{}{
		"internal": {}, "json": {}, "markdown": {}, "text": {},
	}, false)
	for _, family := range []string{"models/protocol", "vectorstores/protocol"} {
		assertImmediateProviderModules(t, root, family, map[string]struct{}{"internal": {}}, true)
	}
}

// Web providers are leaf adapters like every other provider family: a host that
// uses the filesystem or shell tools must not inherit a provider's HTTP stack.
func TestWebProvidersAreLeafModules(t *testing.T) {
	t.Parallel()
	assertImmediateProviderModules(t, repositoryRoot(t), "tools/web", map[string]struct{}{"internal": {}}, true)
}

func TestVectorAndHistoryStoreProvidersAreIndependentAndConformant(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	modules := discoverModules(t, root)

	for _, provider := range discoverVectorProviders(t, root) {
		assertProviderBoundary(t, provider)
		assertVectorConformance(t, provider)
		assertDependencyIsland(t, provider, modules)
	}
	for _, provider := range discoverHistoryStoreProviders(t, root) {
		assertProviderBoundary(t, provider)
		assertHistoryConformance(t, provider)
		assertDependencyIsland(t, provider, modules)
	}
}

func TestIntegrationFamiliesDoNotImportSiblingProviders(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	assertFamilySiblingBoundary(t, root, "retrievers", nil)
	assertFamilySiblingBoundary(t, root, "models", map[string]struct{}{"catalog": {}, "protocol": {}})
	assertFamilySiblingBoundary(t, root, "tools/web", nil)
	assertFamilySiblingBoundary(t, root, "etl", map[string]struct{}{
		"json": {}, "markdown": {}, "text": {},
	})
}

func TestPackageNamesDescribeTheirDirectories(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if entry.IsDir() {
			if shouldSkipRepositoryDir(relative, entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if strings.HasPrefix(string(data), "//go:build ignore\n") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, data, parser.PackageClauseOnly)
		if err != nil {
			return err
		}
		directory := filepath.ToSlash(filepath.Dir(relative))
		if file.Name.Name == "main" && (containsPathSegment(directory, "examples") || containsPathSegment(directory, "cmd")) {
			return nil
		}
		want := filepath.Base(filepath.Dir(path))
		if file.Name.Name != want {
			t.Errorf("%s declares package %s; directory responsibility requires package %s", relative, file.Name.Name, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func discoverModules(t *testing.T, root string) map[string]repositoryModule {
	t.Helper()
	modules := make(map[string]repositoryModule)
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relative = filepath.ToSlash(relative)
		if entry.IsDir() {
			if shouldSkipRepositoryDir(relative, entry.Name()) {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.Name() != "go.mod" {
			return nil
		}

		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		parsed, err := modfile.Parse(path, data, nil)
		if err != nil {
			return err
		}
		if parsed.Module == nil {
			t.Errorf("%s has no module directive", path)
			return nil
		}
		relativeDir := filepath.ToSlash(filepath.Dir(relative))
		if relativeDir == "." {
			t.Errorf("repository root must be a workspace, not a Go module")
			return nil
		}
		wantPath := repositoryModulePrefix + "/" + relativeDir
		modulePath := parsed.Module.Mod.Path
		if modulePath != wantPath {
			t.Errorf("module path does not match directory: %s; want %s", modulePath, wantPath)
		}
		layer := moduleLayer(relativeDir)
		if layer < 0 {
			t.Errorf("module %s has no architecture layer", modulePath)
		}
		if previous, exists := modules[modulePath]; exists {
			t.Errorf("duplicate module path %s in %s and %s", modulePath, previous.dir, relativeDir)
		}
		modules[modulePath] = repositoryModule{path: modulePath, dir: relativeDir, file: parsed, layer: layer}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return modules
}

// isFoundationModule names the modules below Core. They own technical
// mechanisms without AI vocabulary, so frameworks outside Scope depend on them
// without inheriting Core.
func isFoundationModule(dir string) bool {
	return dir == "jsonschema" || dir == "httpguard"
}

func moduleLayer(dir string) int {
	if isFoundationModule(dir) {
		return 0
	}
	switch dir {
	case "core", "skills":
		return 1
	case "agent", "etl", "eval", "otel", "rag", "tools", "safeguard", "session", "models/catalog":
		return 2
	case "a2a", "mcp", "otel/agent", "otel/session", "agent/run/postgres", "session/managed":
		return 3
	case "a2a/managed", "mcp/managed", "otel/eval", "otel/rag":
		return 4
	case "examples":
		return 4
	case "dev/providerconformance", "dev/repoarch":
		return 5
	}
	if providerProtocolFamily(dir) != "" {
		return 2
	}
	for _, prefix := range []string{
		"eval/",
		"etl/",
		"sessionstores/",
		"models/",
		"retrievers/",
		"tokenizers/",
		"tools/",
		"vectorstores/",
	} {
		if strings.HasPrefix(dir, prefix) {
			return 3
		}
	}
	return -1
}

func allowedRepositoryDependency(source, target repositoryModule) bool {
	if isFoundationModule(source.dir) {
		return false
	}
	switch source.dir {
	case "skills", "dev/repoarch":
		return false
	case "core":
		return isFoundationModule(target.dir)
	case "models/catalog":
		return target.dir == "core" || isFoundationModule(target.dir)
	case "examples":
		return target.layer < source.layer && !strings.HasPrefix(target.dir, "dev/")
	case "dev/providerconformance":
		return target.layer < source.layer && target.dir != "examples"
	}
	if target.dir == "core" || isFoundationModule(target.dir) {
		return true
	}
	if family, _, _ := strings.Cut(source.dir, "/"); family == "models" || family == "vectorstores" {
		return providerProtocolFamily(source.dir) == "" && providerProtocolFamily(target.dir) == family
	}
	if source.dir == "mcp/managed" {
		return target.dir == "mcp" || target.dir == "agent" || target.dir == "otel"
	}
	if source.dir == "agent/run/postgres" {
		return target.dir == "agent"
	}
	if source.dir == "session/managed" {
		return target.dir == "session" || target.dir == "agent"
	}
	if strings.HasPrefix(source.dir, "sessionstores/") {
		return target.dir == "session"
	}
	if source.dir == "tools/skills" {
		return target.dir == "skills"
	}
	if strings.HasPrefix(source.dir, "tools/web/") {
		return target.dir == "tools"
	}
	if strings.HasPrefix(source.dir, "retrievers/") {
		return target.dir == "rag"
	}
	if strings.HasPrefix(source.dir, "etl/") {
		return target.dir == "etl"
	}
	if source.dir == "eval/trajectory" {
		return target.dir == "eval" || target.dir == "agent"
	}
	if source.dir == "otel" {
		return false
	}
	if source.dir == "a2a/managed" {
		return target.dir == "a2a" || target.dir == "agent" || target.dir == "otel"
	}
	if source.dir == "a2a" || source.dir == "mcp" {
		return target.dir == "otel"
	}
	// The otel submodules isolate their target's dependency: each requires only
	// its decorated capability and, for the shared telemetry helpers, otel itself.
	if source.dir == "otel/agent" {
		return target.dir == "otel" || target.dir == "agent"
	}
	if source.dir == "otel/eval" {
		return target.dir == "otel" || target.dir == "eval"
	}
	if source.dir == "otel/rag" {
		return target.dir == "otel" || target.dir == "rag"
	}
	if source.dir == "otel/session" {
		return target.dir == "otel" || target.dir == "session"
	}
	return false
}

func providerProtocolFamily(dir string) string {
	family, relative, _ := strings.Cut(dir, "/")
	if (family == "models" || family == "vectorstores") && strings.HasPrefix(relative, "protocol/") {
		return family
	}
	return ""
}

func assertImmediateProviderModules(t *testing.T, root, family string, shared map[string]struct{}, all bool) {
	t.Helper()
	familyDir := filepath.Join(root, filepath.FromSlash(family))
	entries, err := os.ReadDir(familyDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		if _, skip := shared[entry.Name()]; skip {
			continue
		}
		dir := filepath.Join(familyDir, entry.Name())
		if !hasAnyProductionGoFile(t, dir) {
			continue
		}
		if !all && !hasThirdPartyProductionImport(t, dir) {
			continue
		}
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
			t.Errorf("provider %s/%s must own a go.mod: %v", family, entry.Name(), err)
		}
	}
}

func discoverVectorProviders(t *testing.T, root string) []providerPackage {
	t.Helper()
	familyDir := filepath.Join(root, "vectorstores")
	entries, err := os.ReadDir(familyDir)
	if err != nil {
		t.Fatal(err)
	}
	var providers []providerPackage
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "internal" || entry.Name() == "protocol" {
			continue
		}
		if entry.Name() != "postgres" {
			dir := filepath.Join(familyDir, entry.Name())
			if hasProductionGoFiles(t, dir) {
				providers = append(providers, newProvider("vectorstores", entry.Name(), dir))
			}
			continue
		}

		postgresEntries, err := os.ReadDir(filepath.Join(familyDir, "postgres"))
		if err != nil {
			t.Fatal(err)
		}
		for _, postgresEntry := range postgresEntries {
			if !postgresEntry.IsDir() || postgresEntry.Name() == "internal" {
				continue
			}
			relative := "postgres/" + postgresEntry.Name()
			dir := filepath.Join(familyDir, filepath.FromSlash(relative))
			if hasProductionGoFiles(t, dir) {
				providers = append(providers, newProvider("vectorstores", relative, dir))
			}
		}
	}
	slices.SortFunc(providers, func(a, b providerPackage) int { return strings.Compare(a.relative, b.relative) })
	return providers
}

func discoverHistoryStoreProviders(t *testing.T, root string) []providerPackage {
	t.Helper()
	familyDir := filepath.Join(root, "sessionstores")
	entries, err := os.ReadDir(familyDir)
	if err != nil {
		t.Fatal(err)
	}
	var providers []providerPackage
	for _, entry := range entries {
		if !entry.IsDir() || entry.Name() == "internal" {
			continue
		}
		dir := filepath.Join(familyDir, entry.Name())
		if hasProductionGoFiles(t, dir) {
			providers = append(providers, newProvider("sessionstores", entry.Name(), dir))
		}
	}
	slices.SortFunc(providers, func(a, b providerPackage) int { return strings.Compare(a.relative, b.relative) })
	return providers
}

func newProvider(family, relative, dir string) providerPackage {
	return providerPackage{
		family:     family,
		relative:   relative,
		dir:        dir,
		importPath: repositoryModulePrefix + "/" + family + "/" + relative,
	}
}

func assertProviderBoundary(t *testing.T, provider providerPackage) {
	t.Helper()
	entries, err := os.ReadDir(provider.dir)
	if err != nil {
		t.Error(err)
		return
	}
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".go" {
			continue
		}
		path := filepath.Join(provider.dir, entry.Name())
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			t.Errorf("parse %s: %v", path, err)
			continue
		}
		for _, spec := range file.Imports {
			importPath := importPathOf(t, path, spec)
			if !strings.HasSuffix(path, "_test.go") && strings.HasPrefix(importPath, "go.opentelemetry.io/otel") {
				t.Errorf("%s imports OpenTelemetry; provider observability belongs in the otel module", filepath.ToSlash(path))
			}
			assertNoProviderSiblingImport(t, provider, path, importPath)
		}
	}
}

func assertNoProviderSiblingImport(t *testing.T, provider providerPackage, path, importPath string) {
	t.Helper()
	prefix := repositoryModulePrefix + "/" + provider.family + "/"
	if !strings.HasPrefix(importPath, prefix) {
		return
	}
	target := strings.TrimPrefix(importPath, prefix)
	if target == provider.relative || strings.HasPrefix(target, provider.relative+"/") {
		return
	}
	if providerProtocolFamily(provider.family+"/"+target) == provider.family {
		return
	}
	if provider.family == "vectorstores" && strings.HasPrefix(provider.relative, "postgres/") && (target == "postgres" || strings.HasPrefix(target, "postgres/internal/")) {
		return
	}
	t.Errorf("%s imports sibling provider %s", filepath.ToSlash(path), importPath)
}

func assertVectorConformance(t *testing.T, provider providerPackage) {
	t.Helper()
	assertConformanceCall(t, provider, "core/vectorstore/storetest")
}

func assertHistoryConformance(t *testing.T, provider providerPackage) {
	t.Helper()
	assertConformanceCall(t, provider, "session/storetest")
}

func assertConformanceCall(t *testing.T, provider providerPackage, suite string) {
	t.Helper()
	path := filepath.Join(provider.dir, "conformance_test.go")
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
	if err != nil {
		t.Errorf("%s: missing or invalid conformance suite: %v", provider.importPath, err)
		return
	}

	if !suiteRunCalled(t, path, file, repositoryModulePrefix+"/"+suite) {
		t.Errorf("%s must call %s.Run", provider.importPath, suite)
	}
}

// suiteRunCalled reports whether file calls Run on any import of suiteImport.
func suiteRunCalled(t *testing.T, path string, file *ast.File, suiteImport string) bool {
	t.Helper()
	aliases := make(map[string]struct{})
	for _, spec := range file.Imports {
		if importPathOf(t, path, spec) != suiteImport {
			continue
		}
		alias := suiteImport[strings.LastIndexByte(suiteImport, '/')+1:]
		if spec.Name != nil {
			alias = spec.Name.Name
		}
		aliases[alias] = struct{}{}
	}
	found := false
	ast.Inspect(file, func(node ast.Node) bool {
		call, ok := node.(*ast.CallExpr)
		if !ok {
			return !found
		}
		selector, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "Run" {
			return !found
		}
		if identifier, ok := selector.X.(*ast.Ident); ok {
			if _, suiteCall := aliases[identifier.Name]; suiteCall {
				found = true
			}
		}
		return !found
	})
	return found
}

func assertDependencyIsland(t *testing.T, provider providerPackage, modules map[string]repositoryModule) {
	t.Helper()
	relative, err := filepath.Rel(repositoryRoot(t), provider.dir)
	if err != nil {
		t.Error(err)
		return
	}
	relative = filepath.ToSlash(relative)
	owner, ok := moduleForDirectory(modules, relative)
	if !ok {
		t.Errorf("%s has no module owner", provider.importPath)
		return
	}
	wantDir := provider.family + "/" + provider.relative
	if provider.family == "vectorstores" && strings.HasPrefix(provider.relative, "postgres/") {
		wantDir = "vectorstores/postgres"
	}
	if owner.dir != wantDir {
		t.Errorf("%s is owned by module %s; want %s", provider.importPath, owner.dir, wantDir)
	}
}

func assertFamilySiblingBoundary(t *testing.T, root, family string, shared map[string]struct{}) {
	t.Helper()
	familyDir := filepath.Join(root, filepath.FromSlash(family))
	err := filepath.WalkDir(familyDir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || filepath.Ext(path) != ".go" {
			return nil
		}
		relative, err := filepath.Rel(familyDir, path)
		if err != nil {
			return err
		}
		parts := strings.Split(filepath.ToSlash(relative), "/")
		if len(parts) < 2 {
			return nil
		}
		source := parts[0]
		if _, isShared := shared[source]; isShared {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		prefix := repositoryModulePrefix + "/" + family + "/"
		for _, spec := range file.Imports {
			importPath := importPathOf(t, path, spec)
			if !strings.HasPrefix(importPath, prefix) {
				continue
			}
			target := firstPathSegment(strings.TrimPrefix(importPath, prefix))
			// A family-level internal package is shared implementation, never a
			// sibling provider. Its own imports are still checked in this walk.
			if target == source || target == "internal" {
				continue
			}
			if _, isShared := shared[target]; isShared {
				continue
			}
			t.Errorf("%s imports sibling provider %s", filepath.ToSlash(path), importPath)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func hasProductionGoFiles(t *testing.T, dir string) bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !entry.IsDir() && filepath.Ext(entry.Name()) == ".go" && !strings.HasSuffix(entry.Name(), "_test.go") {
			return true
		}
	}
	return false
}

func hasAnyProductionGoFile(t *testing.T, dir string) bool {
	t.Helper()
	found := false
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !entry.IsDir() && filepath.Ext(path) == ".go" && !strings.HasSuffix(path, "_test.go") {
			found = true
			return fs.SkipAll
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func hasThirdPartyProductionImport(t *testing.T, dir string) bool {
	t.Helper()
	found := false
	err := filepath.WalkDir(dir, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() || filepath.Ext(path) != ".go" || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, imported := range file.Imports {
			if isExternalImport(importPathOf(t, path, imported)) {
				found = true
				return fs.SkipAll
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func moduleForDirectory(modules map[string]repositoryModule, dir string) (repositoryModule, bool) {
	var best repositoryModule
	found := false
	for _, module := range modules {
		if dir != module.dir && !strings.HasPrefix(dir, module.dir+"/") {
			continue
		}
		if !found || len(module.dir) > len(best.dir) {
			best, found = module, true
		}
	}
	return best, found
}

func moduleByDir(modules map[string]repositoryModule, dir string) (repositoryModule, bool) {
	for _, module := range modules {
		if module.dir == dir {
			return module, true
		}
	}
	return repositoryModule{}, false
}

func assertAcyclic(t *testing.T, graph map[string][]string, modules map[string]repositoryModule) {
	t.Helper()
	state := make(map[string]uint8, len(modules))
	var stack []string
	var visit func(string)
	visit = func(module string) {
		switch state[module] {
		case 1:
			start := slices.Index(stack, module)
			cycle := append(slices.Clone(stack[start:]), module)
			t.Errorf("module dependency cycle: %s", strings.Join(cycle, " -> "))
			return
		case 2:
			return
		}
		state[module] = 1
		stack = append(stack, module)
		for _, dependency := range graph[module] {
			visit(dependency)
		}
		stack = stack[:len(stack)-1]
		state[module] = 2
	}
	for module := range modules {
		visit(module)
	}
}

func cleanWorkspacePath(path string) string {
	cleaned := filepath.ToSlash(filepath.Clean(path))
	if cleaned == "" {
		return "."
	}
	return strings.TrimPrefix(cleaned, "./")
}

func containsPathSegment(path, want string) bool {
	return slices.Contains(strings.Split(filepath.ToSlash(path), "/"), want)
}

func firstPathSegment(path string) string {
	path = strings.TrimPrefix(filepath.ToSlash(path), "./")
	segment, _, _ := strings.Cut(path, "/")
	return segment
}

func isRepositoryImport(path string) bool {
	return path == repositoryModulePrefix || strings.HasPrefix(path, repositoryModulePrefix+"/")
}

func isThirdPartyImport(path string) bool {
	return strings.Contains(firstPathSegment(path), ".")
}

func shouldSkipRepositoryDir(relative, name string) bool {
	if relative == "." {
		return false
	}
	return strings.HasPrefix(name, ".") || name == "testdata" || name == "vendor"
}

func repositoryRoot(t *testing.T) string {
	t.Helper()
	_, filename, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("resolve architecture test path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(filename), "..", ".."))
}

// A managed retriever delegates indexing and scoring to the remote service.
// It may not manufacture a vector space or emulate a raw vector-store driver.
func TestManagedRetrieverLeavesDoNotDependOnVectorEncodingOrStorage(t *testing.T) {
	t.Parallel()
	walkProductionGoFiles(t, filepath.Join(repositoryRoot(t), "retrievers"), func(path string, _ *token.FileSet, file *ast.File) {
		for _, spec := range file.Imports {
			imported := importPathOf(t, path, spec)
			for _, suffix := range []string{"core/embedding", "core/embeddingclient", "core/vectorstore", "rag/index", "rag/vector"} {
				target := repositoryModulePrefix + "/" + suffix
				if imported == target || strings.HasPrefix(imported, target+"/") {
					t.Errorf("retrievers/%s imports %s; managed retrieval does not own vector encoding or storage", path, imported)
				}
			}
		}
	})
}

func TestSuiteRunCalledIgnoresUnrelatedRunCalls(t *testing.T) {
	const suite = "github.com/Tangerg/scope/core/vectorstore/storetest"
	for name, test := range map[string]struct {
		body string
		want bool
	}{
		"missing":      {`t.Run("unit", func(*testing.T) {})`, false},
		"suite first":  {`storetest.Run(t, nil); t.Run("unit", func(*testing.T) {})`, true},
		"suite last":   {`t.Run("unit", func(*testing.T) {}); storetest.Run(t, nil)`, true},
		"other Runner": {`other.Run(t, nil)`, false},
	} {
		t.Run(name, func(t *testing.T) {
			source := "package p\n\nimport (\n\t\"testing\"\n\n\t\"" + suite + "\"\n)\n\nfunc TestConformance(t *testing.T) { " + test.body + " }\n"
			file, err := parser.ParseFile(token.NewFileSet(), "conformance_test.go", source, 0)
			if err != nil {
				t.Fatal(err)
			}
			if got := suiteRunCalled(t, "conformance_test.go", file, suite); got != test.want {
				t.Fatalf("suiteRunCalled = %t, want %t", got, test.want)
			}
		})
	}
}
