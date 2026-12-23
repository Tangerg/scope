package repoarch

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExamplesConsumePublishedModules(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	consumer := discoverModules(t, root)["github.com/Tangerg/scope/examples"]
	if consumer.file == nil {
		t.Fatal("missing independent examples module")
	}
	if len(consumer.file.Replace) != 0 {
		t.Fatal("examples must consume published modules without replacements")
	}
	args := []string{"list", "-m", "-f", "{{.Path}} {{.Version}} {{.Main}}{{if .Replace}} replaced{{end}}"}
	var expected []string
	for _, requirement := range consumer.file.Require {
		if !strings.HasPrefix(requirement.Mod.Path, "github.com/Tangerg/scope/") {
			continue
		}
		args = append(args, requirement.Mod.Path)
		expected = append(expected, requirement.Mod.Path+" "+requirement.Mod.Version+" false")
	}
	if len(expected) == 0 {
		t.Fatal("examples have no published Scope consumers")
	}
	command := exec.CommandContext(t.Context(), "go", args...)
	command.Dir = filepath.Join(root, "examples")
	command.Env = append(command.Environ(), "GOWORK=off")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("resolve published consumer dependencies: %v\n%s", err, output)
	}
	actual := strings.Split(strings.TrimSpace(string(output)), "\n")
	if !slices.Equal(actual, expected) {
		t.Fatalf("selected consumer modules=%q, want %q", actual, expected)
	}
}

func TestOrdinaryConsumerLoadsOnlyCoreAndItsFoundations(t *testing.T) {
	t.Parallel()
	command := exec.CommandContext(t.Context(), "go", "list", "-deps", "-test", "-f", "{{if .Module}}{{.Module.Path}} {{.ImportPath}}{{end}}", "./chat")
	command.Dir = filepath.Join(repositoryRoot(t), "examples")
	command.Env = append(command.Environ(), "GOWORK=off")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("resolve ordinary consumer dependencies: %v\n%s", err, output)
	}
	seenClient := false
	for line := range strings.Lines(string(output)) {
		module, dependency, _ := strings.Cut(strings.TrimSpace(line), " ")
		if dependency == repositoryModulePrefix+"/core/chatclient" {
			seenClient = true
		}
		dir, owned := strings.CutPrefix(module, repositoryModulePrefix+"/")
		if !owned || dir == "core" || isFoundationModule(dir) {
			continue
		}
		// go list -test names a package that is built for a test PATH
		// [PATH.test], and its test binary PATH.test.
		pkg, _, _ := strings.Cut(dependency, " [")
		if strings.TrimSuffix(pkg, ".test") != repositoryModulePrefix+"/examples/chat" {
			t.Errorf("ordinary consumer or tests load an unexpected Scope package: %s", dependency)
		}
	}
	if !seenClient {
		t.Fatal("ordinary consumer no longer exercises chatclient")
	}
}

func TestExternalMCPExpertHasNoScopeDependency(t *testing.T) {
	t.Parallel()
	command := exec.CommandContext(t.Context(), "go", "list", "-deps", "-f", "{{.ImportPath}}", "./mcp/expert")
	command.Dir = filepath.Join(repositoryRoot(t), "examples")
	command.Env = append(command.Environ(), "GOWORK=off")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("resolve independent MCP expert: %v\n%s", err, output)
	}
	seenSDK := false
	for line := range strings.Lines(string(output)) {
		dependency := strings.TrimSpace(line)
		if dependency == "github.com/Tangerg/go-sdk/mcp" {
			seenSDK = true
		}
		if strings.HasPrefix(dependency, "github.com/Tangerg/scope/") && dependency != "github.com/Tangerg/scope/examples/mcp/expert" {
			t.Errorf("external MCP expert imports Scope: %s", dependency)
		}
	}
	if !seenSDK {
		t.Fatal("external MCP expert does not consume the native SDK")
	}
}

type moduleChecksum struct {
	hash   string
	source string
}

func TestInternalModuleChecksumsAreConsistent(t *testing.T) {
	t.Parallel()
	root := repositoryRoot(t)
	checksums := make(map[string]moduleChecksum)
	for _, module := range discoverModules(t, root) {
		path := filepath.Join(root, filepath.FromSlash(module.dir), "go.sum")
		file, err := os.Open(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			t.Fatal(err)
		}
		scanModuleChecksums(t, file, path, checksums)
		if err := file.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func scanModuleChecksums(
	t *testing.T,
	file *os.File,
	path string,
	checksums map[string]moduleChecksum,
) {
	t.Helper()
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 3 || !isRepositoryImport(fields[0]) {
			continue
		}
		identity := fields[0] + " " + fields[1]
		previous, present := checksums[identity]
		if present && previous.hash != fields[2] {
			t.Errorf(
				"%s has checksum %s in %s and %s in %s",
				identity, previous.hash, previous.source, fields[2], path,
			)
			continue
		}
		checksums[identity] = moduleChecksum{hash: fields[2], source: path}
	}
	if err := scanner.Err(); err != nil {
		t.Errorf("scan %s: %v", path, err)
	}
}
