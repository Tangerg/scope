package repoarch

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAffectedModulesRejectsIncompleteDependencyGraph(t *testing.T) {
	t.Parallel()
	fixture := newScriptFailureFixture(t, "affected-modules.sh")
	fixture.writeWorkspace(t, "core", "consumer")
	fixture.write(t, "consumer/go.mod", "module github.com/Tangerg/scope/consumer\n\nrequire github.com/Tangerg/scope/core invalid-version\n")
	output, err := fixture.run(t, "affected-modules.sh", "base", "head")
	if err == nil || !strings.Contains(output, "consumer/go.mod") {
		t.Fatalf("incomplete dependency enumeration must fail: %v\n%s", err, output)
	}
}

func TestAffectedModulesSelectsBothSidesOfARename(t *testing.T) {
	t.Parallel()
	fixture := newScriptFailureFixture(t, "affected-modules.sh")
	fixture.writeWorkspace(t, "agent", "consumer", "core")
	fixture.write(t, "agent/go.mod", "module github.com/Tangerg/scope/agent\n\nrequire github.com/Tangerg/scope/core v0.0.0\n")
	fixture.write(t, "consumer/go.mod", "module github.com/Tangerg/scope/consumer\n\nrequire github.com/Tangerg/scope/core v0.0.0\n")
	fixture.write(t, "core/value/value.go", "package value\n\nconst Answer = 42\n")
	fixture.git(t, "init", "-q", "-b", "main")
	fixture.git(t, "add", ".")
	fixture.git(t, "commit", "-q", "-m", "base")
	fixture.git(t, "mv", "core/value", "agent/value")
	fixture.git(t, "commit", "-q", "-m", "move")
	output, err := fixture.run(t, "affected-modules.sh", "HEAD~1", "HEAD")
	if err != nil || output != "agent\nconsumer\ncore\n" {
		t.Fatalf("affected modules = %q, %v; want the destination, the source, and the source's consumers", output, err)
	}
}

func TestAffectedModulesPreservesChangedPathBytes(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name string
		path string
	}{
		{name: "non-ascii", path: "core/résumé.go"},
		{name: "tab", path: "core/tab\tname.go"},
		{name: "newline", path: "core/newline\nname.go"},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newScriptFailureFixture(t, "affected-modules.sh")
			fixture.writeWorkspace(t, "consumer", "core")
			fixture.write(t, "consumer/go.mod", "module github.com/Tangerg/scope/consumer\n\nrequire github.com/Tangerg/scope/core v0.0.0\n")
			fixture.write(t, test.path, "package core\nconst Value = 1\n")
			fixture.git(t, "init", "-q", "-b", "main")
			fixture.git(t, "config", "core.quotePath", "true")
			fixture.git(t, "add", ".")
			fixture.git(t, "commit", "-q", "-m", "base")
			fixture.write(t, test.path, "package core\nconst Value = 2\n")
			fixture.git(t, "add", ".")
			fixture.git(t, "commit", "-q", "-m", "change source")
			output, err := fixture.run(t, "affected-modules.sh", "HEAD~1", "HEAD")
			if err != nil || output != "consumer\ncore\n" {
				t.Fatalf("changed path %q selected %q, %v; want its owner and consumers", test.path, output, err)
			}
		})
	}
}

func TestAffectedModulesFindsNestedOwnerAndTransitiveConsumers(t *testing.T) {
	t.Parallel()
	fixture := newScriptFailureFixture(t, "affected-modules.sh")
	fixture.writeWorkspace(t, "core", "consumer", "consumer/child", "middle", "leaf")
	fixture.write(t, "consumer/child/go.mod", "module github.com/Tangerg/scope/consumer/child\n")
	fixture.write(t, "middle/go.mod", "module github.com/Tangerg/scope/middle\n\nrequire github.com/Tangerg/scope/consumer/child v0.0.0\n")
	fixture.write(t, "leaf/go.mod", "module github.com/Tangerg/scope/leaf\n\nrequire github.com/Tangerg/scope/middle v0.0.0\n")
	fixture.git(t, "init", "-q", "-b", "main")
	fixture.git(t, "add", ".")
	fixture.git(t, "commit", "-q", "-m", "base")
	fixture.write(t, "consumer/child/value.go", "package child\nconst Value = 2\n")
	fixture.git(t, "add", ".")
	fixture.git(t, "commit", "-q", "-m", "change nested module")
	output, err := fixture.run(t, "affected-modules.sh", "HEAD~1", "HEAD")
	if err != nil || output != "consumer/child\nleaf\nmiddle\n" {
		t.Fatalf("affected modules = %q, %v", output, err)
	}
}

func TestVulnerabilityCheckRejectsIncompletePackageList(t *testing.T) {
	t.Parallel()
	fixture := newScriptFailureFixture(t, "check-vulnerabilities.sh")
	fixture.write(t, "scripts/module-packages.sh", `#!/usr/bin/env bash
echo github.com/Tangerg/scope/consumer
echo package-enumeration-failed >&2
exit 23
`)
	fixture.write(t, "bin/govulncheck", "#!/usr/bin/env bash\necho vulnerability-scan >> \"$SCRIPT_CALLS\"\necho '{}'\n")
	output, err := fixture.run(t, "check-vulnerabilities.sh", "consumer")
	if err == nil || !strings.Contains(output, "package-enumeration-failed") || strings.Contains(fixture.calls(t), "vulnerability-scan") {
		t.Fatalf("incomplete package enumeration must stop before scanning: %v\n%s", err, output)
	}
}

func TestVulnerabilityCheckRejectsUnreadableReport(t *testing.T) {
	t.Parallel()
	for _, boundary := range []string{"reachable", "imported"} {
		t.Run(boundary, func(t *testing.T) {
			fixture := newScriptFailureFixture(t, "check-vulnerabilities.sh")
			fixture.write(t, "scripts/module-packages.sh", "#!/usr/bin/env bash\necho github.com/Tangerg/scope/consumer\n")
			fixture.write(t, "bin/govulncheck", "#!/usr/bin/env bash\necho '{}'\n")
			fixture.write(t, "bin/jq", `#!/usr/bin/env bash
if [[ "$SCRIPT_FAILURE" == reachable || "$*" == *'| not)'* ]]; then
  if [[ "$SCRIPT_FAILURE" == imported ]]; then echo GO-2026-9999; fi
  echo vulnerability-report-unreadable >&2
  exit 23
fi
exec "$SCRIPT_REAL_JQ" "$@"
`)
			fixture.env = append(fixture.env, "SCRIPT_FAILURE="+boundary)
			output, err := fixture.run(t, "check-vulnerabilities.sh", "consumer")
			if err == nil || !strings.Contains(output, "vulnerability-report-unreadable") || strings.Contains(output, "no reachable vulnerabilities") {
				t.Fatalf("unreadable %s findings must fail: %v\n%s", boundary, err, output)
			}
		})
	}
}

func TestVulnerabilityCheckAcceptsEmptyFindings(t *testing.T) {
	t.Parallel()
	fixture := newScriptFailureFixture(t, "check-vulnerabilities.sh")
	fixture.write(t, "scripts/module-packages.sh", "#!/usr/bin/env bash\necho github.com/Tangerg/scope/consumer\n")
	fixture.write(t, "bin/govulncheck", "#!/usr/bin/env bash\necho '{}'\n")
	output, err := fixture.run(t, "check-vulnerabilities.sh", "consumer")
	if err != nil || output != "consumer: no reachable vulnerabilities\n" {
		t.Fatalf("empty findings must remain a successful clean scan: %v\n%s", err, output)
	}
}

func TestVulnerabilityCheckRejectsReachableFindings(t *testing.T) {
	t.Parallel()
	for _, module := range []string{"consumer", "models/ollama"} {
		t.Run(module, func(t *testing.T) {
			for _, id := range []string{
				"GO-2025-3557", "GO-2025-3558", "GO-2025-3559", "GO-2025-3582",
				"GO-2025-3689", "GO-2025-3695", "GO-2025-3824", "GO-2025-4251",
				"GO-2026-9999",
			} {
				t.Run(id, func(t *testing.T) {
					fixture := newScriptFailureFixture(t, "check-vulnerabilities.sh")
					fixture.write(t, module+"/go.mod", "module github.com/Tangerg/scope/"+module+"\n")
					fixture.write(t, "scripts/module-packages.sh", "#!/usr/bin/env bash\necho github.com/Tangerg/scope/"+module+"\n")
					fixture.write(t, "bin/govulncheck", `#!/usr/bin/env bash
cat <<'REPORT'
{"osv":{"id":"`+id+`","affected":[{"ranges":[{"events":[{"introduced":"0"}]}]}]}}
{"finding":{"osv":"`+id+`","trace":[{"module":"github.com/ollama/ollama","version":"v0.32.5","function":"GenerateHandler"}]}}
REPORT
`)
					output, err := fixture.run(t, "check-vulnerabilities.sh", module)
					if exit, ok := errors.AsType[*exec.ExitError](err); !ok || exit.ExitCode() != 1 ||
						output != module+": reachable vulnerabilities:\n  "+id+"\n" {
						t.Fatalf("reachable finding %s in %s must fail: %v\n%s", id, module, err, output)
					}
				})
			}
		})
	}
}

func TestVulnerabilityCheckReportsNonReachableFindings(t *testing.T) {
	t.Parallel()
	fixture := newScriptFailureFixture(t, "check-vulnerabilities.sh")
	fixture.write(t, "scripts/module-packages.sh", "#!/usr/bin/env bash\necho github.com/Tangerg/scope/consumer\n")
	fixture.write(t, "bin/govulncheck", `#!/usr/bin/env bash
cat <<'REPORT'
{"finding":{"osv":"GO-2026-9999","trace":[{"module":"example.com/dependency","version":"v1.0.0"}]}}
REPORT
`)
	output, err := fixture.run(t, "check-vulnerabilities.sh", "consumer")
	if err != nil || output != "consumer: no reachable vulnerabilities\nconsumer: informational non-reachable module findings: GO-2026-9999\n" {
		t.Fatalf("non-reachable findings must remain informational: %v\n%s", err, output)
	}
}

func TestReleaseRejectsIncompleteMetadataBeforeGates(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		boundary string
		want     string
	}{
		{"workspace", "go.work"},
		{"requirements", "consumer/go.mod"},
		{"cycle", "internal module dependency cycle"},
		{"tags", "metadata-failed:tags"},
		{"status-1", "metadata-failed:status-1"},
		{"resume-diff", "metadata-failed:resume-diff"},
	} {
		t.Run(test.boundary, func(t *testing.T) {
			fixture := newScriptFailureFixture(t, "release.sh")
			fixture.prepareRelease(t, test.boundary)
			output, err := fixture.run(t, "release.sh", "v0.0.2")
			calls := fixture.calls(t)
			if err == nil || !strings.Contains(output, test.want) || strings.Contains(calls, "repository-gates") || strings.Contains(calls, "git tag -a") {
				t.Fatalf("%s metadata failure must stop before staging or gates: %v\n%s\ncalls:\n%s", test.boundary, err, output, calls)
			}
		})
	}
}

func TestReleaseRejectsIncompleteStagingBeforeGates(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		boundary  string
		forbidden string
	}{
		{boundary: "status-2", forbidden: "mod tidy"},
		{boundary: "tidy", forbidden: "git tag -a"},
		{boundary: "status-3", forbidden: "repository-gates"},
	} {
		t.Run(test.boundary, func(t *testing.T) {
			fixture := newScriptFailureFixture(t, "release.sh")
			fixture.prepareRelease(t, test.boundary)
			output, err := fixture.run(t, "release.sh", "v0.0.2")
			calls := fixture.calls(t)
			if err == nil || !strings.Contains(output, "metadata-failed:"+test.boundary) ||
				strings.Contains(calls, "repository-gates") || strings.Contains(calls, test.forbidden) {
				t.Fatalf("%s metadata failure must stop subsequent release work: %v\n%s\ncalls:\n%s", test.boundary, err, output, calls)
			}
		})
	}
}

func TestReleaseRejectsIncompleteMetadataAfterGates(t *testing.T) {
	t.Parallel()
	fixture := newScriptFailureFixture(t, "release.sh")
	fixture.prepareRelease(t, "status-4")
	output, err := fixture.run(t, "release.sh", "v0.0.2")
	calls := fixture.calls(t)
	if err == nil || !strings.Contains(output, "metadata-failed:status-4") ||
		!strings.Contains(calls, "repository-gates") || strings.Contains(calls, "git push") {
		t.Fatalf("failed status after gates must stop publication: %v\n%s\ncalls:\n%s", err, output, calls)
	}
}

type scriptFailureFixture struct {
	root string
	env  []string
}

func newScriptFailureFixture(t *testing.T, script string) scriptFailureFixture {
	t.Helper()
	// Scripts resolve their root physically; a symlinked temporary directory
	// (/var on macOS) must name the same path the script sees.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	realJQ, err := exec.LookPath("jq")
	if err != nil {
		t.Fatal(err)
	}
	fixture := scriptFailureFixture{
		root: root,
		env: checkEnvironment(
			"PATH="+filepath.Join(root, "bin")+string(os.PathListSeparator)+os.Getenv("PATH"),
			"SCRIPT_ROOT="+root,
			"SCRIPT_CALLS="+filepath.Join(root, "calls"),
			"SCRIPT_REAL_JQ="+realJQ,
			// A present snapshot keeps the vulnerability script off the network
			// and out of any database directory the enclosing check pass shares.
			"VULN_DB_DIR="+filepath.Join(root, "vulndb"),
		),
	}
	data, err := os.ReadFile(filepath.Join(repositoryRoot(t), "scripts", script))
	if err != nil {
		t.Fatal(err)
	}
	fixture.write(t, "scripts/"+script, string(data))
	fixture.write(t, "vulndb/db/index/db.json", "{}\n")
	fixture.write(t, "core/go.mod", "module github.com/Tangerg/scope/core\n")
	fixture.write(t, "consumer/go.mod", "module github.com/Tangerg/scope/consumer\n")
	if script == "affected-modules.sh" || script == "release.sh" {
		copyWorkspaceCommand(t, root)
		if script == "release.sh" {
			helper, err := os.ReadFile(filepath.Join(repositoryRoot(t), "scripts", "verified-release.sh"))
			if err != nil {
				t.Fatal(err)
			}
			fixture.write(t, "scripts/verified-release.sh", string(helper))
			realGo, err := exec.LookPath("go")
			if err != nil {
				t.Fatal(err)
			}
			fixture.env = append(fixture.env, "SCRIPT_REAL_GO="+realGo)
		}
	}
	return fixture
}

func (s scriptFailureFixture) writeWorkspace(t *testing.T, dirs ...string) {
	t.Helper()
	s.write(t, "go.work", "use (\n\t./"+strings.Join(dirs, "\n\t./")+"\n)\n")
}

// checkEnvironment is the ambient environment with every check.sh selector
// cleared, so a fixture run inside a scoped check job sees only what it sets.
func checkEnvironment(extra ...string) []string {
	return append(append(os.Environ(), "MODULE=", "FAST=", "CHECK_SCOPE="), extra...)
}

func (s scriptFailureFixture) write(t *testing.T, name, content string) {
	t.Helper()
	path := filepath.Join(s.root, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
		t.Fatal(err)
	}
}

func (s scriptFailureFixture) run(t *testing.T, script string, args ...string) (string, error) {
	t.Helper()
	command := exec.CommandContext(t.Context(), "bash", append([]string{"scripts/" + script}, args...)...)
	command.Dir = s.root
	command.Env = s.env
	output, err := command.CombinedOutput()
	return string(output), err
}

func (s scriptFailureFixture) git(t *testing.T, args ...string) {
	t.Helper()
	command := exec.CommandContext(t.Context(), "git", append([]string{"-c", "user.name=test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false"}, args...)...)
	command.Dir = s.root
	command.Env = s.env
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, output)
	}
}

func (s scriptFailureFixture) calls(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.root, "calls"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (s *scriptFailureFixture) prepareRelease(t *testing.T, boundary string) {
	t.Helper()
	s.env = append(s.env, "SCRIPT_FAILURE="+boundary)
	s.writeWorkspace(t, "consumer")
	switch boundary {
	case "workspace":
		s.write(t, "go.work", "use (\n")
	case "requirements":
		s.write(t, "consumer/go.mod", "module github.com/Tangerg/scope/consumer\n\nrequire github.com/Tangerg/scope/core invalid-version\n")
	case "cycle":
		s.writeWorkspace(t, "core", "consumer")
		s.write(t, "core/go.mod", "module github.com/Tangerg/scope/core\n\nrequire github.com/Tangerg/scope/consumer v0.0.0\n")
		s.write(t, "consumer/go.mod", "module github.com/Tangerg/scope/consumer\n\nrequire github.com/Tangerg/scope/core v0.0.0\n")
	}
	s.write(t, "bin/gh", `#!/usr/bin/env bash
if [[ "$*" == 'repo view https://github.com/tangerg/scope --json nameWithOwner' ]]; then
  echo '{"nameWithOwner":"Tangerg/scope"}'
  exit 0
fi
echo "unexpected-gh:$*" >&2
exit 42
`)
	s.write(t, "scripts/check.sh", `#!/usr/bin/env bash
echo repository-gates >> "$SCRIPT_CALLS"
case "$SCRIPT_FAILURE" in
  status-4) exit 0 ;;
  *) exit 41 ;;
esac
`)
	s.write(t, "bin/go", `#!/usr/bin/env bash
printf 'go %s\n' "$*" >> "$SCRIPT_CALLS"
if [[ "$1" == -C && "${3:-}" == run && "${5:-}" == release-* ]]; then
  exec env GOPROXY=off "$SCRIPT_REAL_GO" "$@"
fi
case "$*" in
  'env GOMODCACHE') echo "$SCRIPT_ROOT/cache" ;;
  'env GOPROXY') echo off ;;
  *'mod tidy')
    if [[ "$SCRIPT_FAILURE" == tidy ]]; then echo metadata-failed:tidy >&2; exit 23; fi
    ;;
  *'mod tidy -diff'|*'test -run ^$ ./...'|'clean -modcache'|'list -m all') ;;
  'mod download -json '*) echo '{"Sum":"fixture","GoModSum":"fixture"}' ;;
  *) echo "unexpected-go:$*" >&2; exit 42 ;;
esac
`)
	s.write(t, "bin/git", `#!/usr/bin/env bash
printf 'git %s\n' "$*" >> "$SCRIPT_CALLS"
case "$*" in
  'branch --show-current') echo main ;;
  'remote get-url --all origin'|'remote get-url --push --all origin') echo https://github.com/Tangerg/scope.git ;;
  'status --porcelain')
    count=0
    if [[ -f "$SCRIPT_ROOT/status-count" ]]; then read -r count < "$SCRIPT_ROOT/status-count"; fi
    count=$((count+1))
    echo "$count" > "$SCRIPT_ROOT/status-count"
    if [[ "$SCRIPT_FAILURE" == "status-$count" ]]; then echo "metadata-failed:$SCRIPT_FAILURE" >&2; exit 23; fi
    ;;
  'fetch --prune --tags origin'|'ls-remote --tags origin'|'merge-base --is-ancestor '*) ;;
  'rev-parse HEAD'|'rev-parse origin/main') echo remote-head ;;
  'tag --list '*)
    echo consumer/v0.0.1
    if [[ "$SCRIPT_FAILURE" == tags ]]; then echo metadata-failed:tags >&2; exit 23; fi
    ;;
  'rev-parse -q --verify refs/tags/'*)
    if [[ "$SCRIPT_FAILURE" != resume-diff ]]; then exit 1; fi
    echo existing-tag
    ;;
  'cat-file -t '*) echo tag ;;
  'rev-list -n 1 '*) echo release-commit ;;
  'diff --name-only '*)
    echo consumer/go.mod
    echo metadata-failed:resume-diff >&2
    exit 23
    ;;
  'diff --cached --quiet'|'add -- '*|'tag -a '*) ;;
  'push '*) echo publication-boundary-reached >&2; exit 41 ;;
  *) echo "unexpected-git:$*" >&2; exit 42 ;;
esac
`)
}
