package repoarch

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The isolation check tests what the developer sees: unstaged edits and new
// files count, deleted and ignored files do not, and the checkout stays as it was.
func TestCandidateTestsCurrentWorktreeWithoutChangingCheckout(t *testing.T) {
	t.Parallel()
	fixture := newScriptFixture(t)
	fixture.writeWorkspace(t)
	fixture.git(t, "init", "-q", "-b", "main")
	fixture.git(t, "add", ".")
	fixture.git(t, "commit", "-q", "-m", "fixture")

	fixture.write(t, "core/value.go", "package core\nconst Value = 99\n")
	fixture.write(t, "consumer/deleted_test.go", "package consumer\nimport \"testing\"\nfunc TestDeleted(t *testing.T) { t.Fatal(\"deleted file was included\") }\n")
	fixture.git(t, "add", "core/value.go", "consumer/deleted_test.go")
	if err := os.Remove(filepath.Join(fixture.root, "consumer/deleted_test.go")); err != nil {
		t.Fatal(err)
	}
	fixture.write(t, "core/value.go", "package core\nconst Value = 3\n")
	fixture.write(t, "consumer/data with spaces.txt", "current contents\n")
	fixture.write(t, "consumer/ignored_test.go", "not Go source\n")
	fixture.write(t, "consumer/value_test.go", `package consumer
import (
 "os"
 "os/exec"
 "strings"
 "testing"
 "github.com/Tangerg/scope/core"
)
func TestCandidateDependency(t *testing.T) {
 if core.Value != 3 { t.Fatalf("candidate value = %d, want 3", core.Value) }
 command := exec.Command("go", "list", "-m", "-f", "{{.Main}}|{{if .Replace}}replaced{{end}}|{{.Version}}", "github.com/Tangerg/scope/core")
 output, err := command.CombinedOutput()
 if err != nil || !strings.HasPrefix(string(output), "false||v0.0.0-candidate.h") {
  t.Fatalf("candidate dependency must be an ordinary module: %v %s", err, output)
 }
 data, err := os.ReadFile("data with spaces.txt")
 if err != nil || string(data) != "current contents\n" { t.Fatalf("current new file = %q, %v", data, err) }
}
`)
	protected := make(map[string][]byte)
	for _, name := range []string{".git/index", "go.work", "core/go.mod", "consumer/go.mod"} {
		data, err := os.ReadFile(filepath.Join(fixture.root, name))
		if err != nil {
			t.Fatal(err)
		}
		protected[name] = data
	}
	head := fixture.output(t, "git", "rev-parse", "HEAD")

	if output, err := fixture.run(t, "bash", "scripts/check-candidate.sh", "consumer"); err != nil {
		t.Fatalf("candidate: %v\n%s", err, output)
	}
	for name, want := range protected {
		if data, err := os.ReadFile(filepath.Join(fixture.root, name)); err != nil || !bytes.Equal(data, want) {
			t.Errorf("candidate changed %s: %v", name, err)
		}
	}
	if current := fixture.output(t, "git", "rev-parse", "HEAD"); current != head {
		t.Fatalf("candidate changed HEAD to %s, want %s", current, head)
	}
}

func TestCandidateReportsFailureAndChecksRemainingModules(t *testing.T) {
	t.Parallel()
	fixture := newScriptFixture(t)
	fixture.writeWorkspace(t)
	fixture.write(t, "core/value_test.go", "package core\nimport \"testing\"\nfunc TestValue(t *testing.T) {}\n")
	fixture.write(t, "consumer/failing_test.go", "package consumer\nimport \"testing\"\nfunc TestRejected(t *testing.T) { t.Fatal(\"candidate-behavior-failed\") }\n")
	fixture.git(t, "init", "-q", "-b", "main")

	output, err := fixture.run(t, "bash", "scripts/check-candidate.sh", "consumer", "core")
	if err == nil || !strings.Contains(output, "candidate-behavior-failed") ||
		!strings.Contains(output, "candidate checks failed: consumer\n") ||
		!strings.Contains(output, "ok  \tgithub.com/Tangerg/scope/core") {
		t.Fatalf("a failed module must fail the check after the remaining modules ran: %v\n%s", err, output)
	}
}

// A release must tag each dependency layer only after pinning it to the tags
// below, refuse a source CI has not passed, and push the branch and every tag
// together; rerunning a pushed version only republishes the GitHub release.
func TestReleaseTagsEachLayerAtItsPinnedCommit(t *testing.T) {
	t.Parallel()
	fixture := newScriptFixture(t)
	fixture.writeWorkspace(t)
	fixture.copy(t, "scripts/release.sh")
	fixture.write(t, "bin/gh", `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$RELEASE_GH_LOG"
case "$1 $2" in
  "run list") echo "$RELEASE_CI_PASSED" ;;
  "release view") [[ -f "$RELEASE_GH_LOG.published" ]] ;;
  "release create") touch "$RELEASE_GH_LOG.published" ;;
  "release edit") ;;
  *) exit 42 ;;
esac
`)
	fixture.write(t, ".gitignore", "/bin/\n/gh.log*\n")
	remote := filepath.Join(t.TempDir(), "remote.git")
	fixture.git(t, "init", "-q", "--bare", "-b", "main", remote)
	fixture.git(t, "init", "-q", "-b", "main")
	fixture.git(t, "add", ".")
	fixture.git(t, "commit", "-q", "-m", "fixture")
	fixture.git(t, "tag", "-a", "core/v0.0.1", "-m", "core")
	fixture.git(t, "tag", "-a", "consumer/v0.0.1", "-m", "consumer")
	fixture.git(t, "remote", "add", "origin", remote)
	fixture.write(t, "core/value.go", "package core\nconst Value = 3\n")
	fixture.git(t, "commit", "-q", "-am", "feat(core)!: raise the value\n\nThree is enough.\n\nBREAKING CHANGE: Value is 3.\n\nCo-Authored-By: Somebody <somebody@example.test>")
	fixture.git(t, "push", "-q", "--atomic", "origin", "main", "core/v0.0.1", "consumer/v0.0.1")
	log := filepath.Join(fixture.root, "gh.log")
	fixture.env = append(fixture.env,
		"PATH="+filepath.Join(fixture.root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
		"RELEASE_GH_LOG="+log,
	)

	release := func(ciPassed string) (string, error) {
		return fixture.run(t, "env", "RELEASE_CI_PASSED="+ciPassed, "bash", "scripts/release.sh", "v0.0.2")
	}
	if output, err := release("0"); err == nil || !strings.Contains(output, "CI has not passed") {
		t.Fatalf("release of an unverified source: %v\n%s", err, output)
	}
	if tags := fixture.output(t, "git", "tag", "--list", "*/v0.0.2"); tags != "" {
		t.Fatalf("an unverified source was tagged: %s", tags)
	}
	if output, err := release("1"); err != nil {
		t.Fatalf("release: %v\n%s", err, output)
	}

	inRemote := func(args ...string) string {
		return fixture.output(t, append([]string{"git", "-C", remote}, args...)...)
	}
	head := inRemote("rev-parse", "main")
	if consumer := inRemote("rev-parse", "consumer/v0.0.2^{commit}"); consumer != head {
		t.Fatalf("consumer/v0.0.2 = %s, want the pushed main %s", consumer, head)
	}
	if manifest := inRemote("show", "consumer/v0.0.2:consumer/go.mod"); !strings.Contains(manifest, "github.com/Tangerg/scope/core v0.0.2") {
		t.Fatalf("consumer/v0.0.2 is not pinned to core/v0.0.2:\n%s", manifest)
	}
	inRemote("merge-base", "--is-ancestor", "core/v0.0.2", "consumer/v0.0.2")

	if output, err := release("1"); err != nil {
		t.Fatalf("republish: %v\n%s", err, output)
	}
	if again := inRemote("rev-parse", "main"); again != head {
		t.Fatalf("republishing moved main from %s to %s", head, again)
	}
	calls, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(calls), "release create core/v0.0.2 ") || !strings.Contains(string(calls), "release edit core/v0.0.2 ") {
		t.Fatalf("GitHub release was not created and then republished:\n%s", calls)
	}
	change := fixture.output(t, "git", "log", "-1", "--format=%h", "--grep=raise the value")
	notes := "## Breaking changes\n\n### feat(core)!: raise the value\n\n- Value is 3.\n\n## Changes\n\n- feat(core)!: raise the value (" + change + ")\n\n## Modules\n"
	if strings.Count(string(calls), notes) != 2 {
		t.Fatalf("the notes of both publications do not say what changed since core/v0.0.1:\n%s", calls)
	}
}

// scriptFixture is a throwaway repository root that runs copies of the
// repository scripts with Git isolated from the developer's configuration.
type scriptFixture struct {
	root string
	env  []string
}

func newScriptFixture(t *testing.T) *scriptFixture {
	t.Helper()
	// Scripts resolve their root physically; a symlinked temporary directory
	// (/var on macOS) must name the same path the script sees.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &scriptFixture{root: root, env: append(os.Environ(),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Scope fixture", "GIT_AUTHOR_EMAIL=fixture@example.test",
		"GIT_COMMITTER_NAME=Scope fixture", "GIT_COMMITTER_EMAIL=fixture@example.test",
	)}
	f.copy(t, "scripts/check-candidate.sh", "dev/repoarch/cmd/workspace/main.go", "dev/repoarch/go.mod", "dev/repoarch/go.sum")
	return f
}

// writeWorkspace declares core and a consumer that requires a core version
// no proxy has, so only the staged or tagged sources can satisfy it.
func (s *scriptFixture) writeWorkspace(t *testing.T) {
	t.Helper()
	s.write(t, "go.work", "go 1.27.0\n\nuse (\n\t./core\n\t./consumer\n)\n")
	s.write(t, "core/go.mod", "module github.com/Tangerg/scope/core\n\ngo 1.27.0\n")
	s.write(t, "core/value.go", "package core\nconst Value = 2\n")
	s.write(t, "consumer/go.mod", "module github.com/Tangerg/scope/consumer\n\ngo 1.27.0\n\nrequire github.com/Tangerg/scope/core v0.0.1\n")
	s.write(t, "consumer/consumer.go", "package consumer\nimport \"github.com/Tangerg/scope/core\"\nconst Value = core.Value\n")
	s.write(t, ".gitignore", "/consumer/ignored_test.go\n")
}

func (s *scriptFixture) copy(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(repositoryRoot(t), filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		s.write(t, name, string(data))
	}
}

func (s *scriptFixture) write(t *testing.T, name, content string) {
	t.Helper()
	path := filepath.Join(s.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
}

func (s *scriptFixture) run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	command := exec.CommandContext(t.Context(), args[0], args[1:]...)
	command.Dir = s.root
	command.Env = s.env
	output, err := command.CombinedOutput()
	return string(output), err
}

func (s *scriptFixture) output(t *testing.T, args ...string) string {
	t.Helper()
	output, err := s.run(t, args...)
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, output)
	}
	return strings.TrimSpace(output)
}

func (s *scriptFixture) git(t *testing.T, args ...string) {
	t.Helper()
	s.output(t, append([]string{"git"}, args...)...)
}
