package repoarch

import (
	"bufio"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type moduleChecksum struct {
	hash   string
	source string
}

func TestReleaseEntryIsRunnableAndNeverRewritesTags(t *testing.T) {
	t.Parallel()
	path := filepath.Join(repositoryRoot(t), "scripts", "release.sh")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&0o111 == 0 {
		t.Error("scripts/release.sh must be executable")
	}
	if output, syntaxErr := exec.Command("bash", "-n", path).CombinedOutput(); syntaxErr != nil {
		t.Fatalf("scripts/release.sh syntax: %v\n%s", syntaxErr, output)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Behavior is held by the release fixtures; the script text is checked
	// only for operations no release path may contain.
	script := string(data)
	for _, forbidden := range []string{
		"tag -d",
		"--force",
		"push -f",
		"push --tags",
	} {
		if strings.Contains(script, forbidden) {
			t.Errorf("scripts/release.sh contains mutable or aggregate tag operation %q", forbidden)
		}
	}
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

func TestReleasePublishesNotesFromVerifiedModuleTags(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"new", "resume", "existing"} {
		t.Run(mode, func(t *testing.T) {
			fixture := newReleasePublicationFixture(t, mode, "")
			output, err := fixture.run(t, "release.sh", "v0.0.2")
			if err != nil {
				t.Fatalf("release: %v\n%s\ncalls:\n%s", err, output, fixture.calls(t))
			}
			data, err := os.ReadFile(filepath.Join(fixture.root, "published-notes"))
			if err != nil {
				t.Fatal(err)
			}
			const want = "## Modules\n\n| Module | Tag | Commit |\n| --- | --- | --- |\n" +
				"| `github.com/Tangerg/scope/core` | [core/v0.0.2](https://github.com/fixture/scope/tree/core/v0.0.2) | [1111111111111111111111111111111111111111](https://github.com/fixture/scope/commit/1111111111111111111111111111111111111111) |\n" +
				"| `github.com/Tangerg/scope/consumer` | [consumer/v0.0.2](https://github.com/fixture/scope/tree/consumer/v0.0.2) | [2222222222222222222222222222222222222222](https://github.com/fixture/scope/commit/2222222222222222222222222222222222222222) |\n"
			if string(data) != want {
				t.Fatalf("notes must derive each module's own tagged commit:\n%s", data)
			}
			calls := fixture.calls(t)
			if strings.Contains(calls, "staged-cache "+filepath.Join(fixture.root, "cache")+"\n") ||
				strings.Contains(calls, "cleanup-cache "+filepath.Join(fixture.root, "cache")+"\n") {
				t.Fatalf("release must not use or clean the borrowed module cache:\n%s", calls)
			}
			var staged bool
			for line := range strings.SplitSeq(calls, "\n") {
				if path, found := strings.CutPrefix(line, "staged-cache "); found {
					if !strings.HasPrefix(path, "/tmp/scope-release.") || !strings.HasSuffix(path, "/staged-modcache") {
						t.Fatalf("staging did not use the release's isolated module cache: %s", path)
					}
					staged = true
				}
			}
			if !staged {
				t.Fatal("release did not verify its tagged source archives")
			}
			if cacheMarker, readErr := os.ReadFile(filepath.Join(fixture.root, "cache", "borrowed")); readErr != nil || string(cacheMarker) != "preserve" {
				t.Fatalf("borrowed module cache was modified: %v", readErr)
			}
			for _, cache := range []string{"staged-modcache", "published-modcache"} {
				if !regexp.MustCompile(`cleanup-cache /tmp/scope-release\.[^/\n]+/` + cache + `\n`).MatchString(calls) {
					t.Fatalf("release did not clean its %s:\n%s", cache, calls)
				}
			}
			action := "create"
			if mode == "existing" {
				action = "edit"
			}
			if !strings.Contains(calls, "gh release "+action+" core/v0.0.2 --repo github.com/fixture/scope --verify-tag --notes-file ") ||
				!strings.Contains(calls, "--title Scope v0.0.2 --latest") {
				t.Fatalf("release must use the verified origin and existing module tag:\n%s", calls)
			}
			if mode != "new" && (strings.Contains(calls, "git push") || strings.Contains(calls, "repository-gates") || strings.Contains(calls, "git diff --name-only")) {
				t.Fatalf("published tags must resume from their own source without staging or pushing:\n%s", calls)
			}
			const atomicPush = "git push --atomic origin refs/heads/main:refs/heads/main " +
				"refs/tags/core/v0.0.2:refs/tags/core/v0.0.2 refs/tags/consumer/v0.0.2:refs/tags/consumer/v0.0.2\n"
			if mode == "new" && (strings.Count(calls, "git push") != 1 || !strings.Contains(calls, atomicPush)) {
				t.Fatalf("the branch and its new tags must be published in one atomic push:\n%s", calls)
			}
			if mode == "new" {
				gatesAt := strings.Index(calls, "repository-gates\n")
				coreTagAt := strings.Index(calls, "git tag -a core/v0.0.2")
				consumerPin := "go -C " + fixture.root + "/consumer mod edit -require=github.com/Tangerg/scope/core@v0.0.2\n"
				pinAt := strings.Index(calls, consumerPin)
				dependenciesAt := strings.Index(calls, "git tag -a consumer/v0.0.2")
				pushAt := strings.Index(calls, atomicPush)
				if coreTagAt < 0 || pinAt <= coreTagAt || dependenciesAt <= pinAt || gatesAt <= dependenciesAt || pushAt <= gatesAt ||
					strings.Count(calls, consumerPin) != 1 || strings.Count(calls, "repository-gates\n") != 1 {
					t.Fatalf("freeze a dependency before pinning it, then run the gates once before publishing:\n%s", calls)
				}
				var pins int
				for line := range strings.SplitSeq(calls, "\n") {
					if strings.HasPrefix(line, "git add -- ") {
						pins++
						if !strings.HasSuffix(line, "/go.work.sum") {
							t.Fatalf("a layer pin was staged without the workspace checksums it changes: %s", line)
						}
					}
				}
				if pins != 2 || strings.Count(calls, "go list -m all\n") != pins ||
					strings.Index(calls, "go list -m all\n") > strings.Index(calls, "git add -- ") {
					t.Fatalf("each layer pin must refresh go.work.sum before staging it:\n%s", calls)
				}
			}
			publishedAt := strings.Index(calls, "gh release "+action)
			for _, module := range []string{"core", "consumer"} {
				download := "public-download github.com/Tangerg/scope/" + module + "@v0.0.2"
				verifiedAt := strings.Index(calls, download)
				if verifiedAt < 0 || verifiedAt > publishedAt {
					t.Fatalf("%s must be remotely downloadable before publishing notes:\n%s", module, calls)
				}
			}
		})
	}
}

func TestReleaseDoesNotPublishUnverifiedNotes(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		mode     string
		boundary string
		message  string
	}{
		{mode: "new", boundary: "remote-mismatch", message: "remote verification failed for core/v0.0.2"},
		{mode: "resume", boundary: "remote-mismatch", message: "remote verification failed for core/v0.0.2"},
		{mode: "new", boundary: "public-download", message: "published-download-failed"},
		{mode: "new", boundary: "public-download-json", message: "public-download-json-failed"},
		{mode: "resume", boundary: "public-download", message: "published-download-failed"},
		{mode: "resume", boundary: "archive-mismatch", message: "published archive differs from its tagged source"},
		{mode: "new", boundary: "manifest-mismatch", message: "consumer/v0.0.2 published archive differs"},
		{mode: "resume", boundary: "release-list", message: "release-list-failed"},
		{mode: "resume", boundary: "invalid-list", message: "invalid GitHub release list"},
		{mode: "resume", boundary: "different-push-repository", message: "fetch and push repositories differ"},
		{mode: "resume", boundary: "multiple-fetch-urls", message: "must have exactly one fetch URL"},
		{mode: "resume", boundary: "multiple-push-urls", message: "must have exactly one push URL"},
		{mode: "resume", boundary: "repository-lookup", message: "repository-lookup-failed"},
	} {
		t.Run(test.mode+"/"+test.boundary, func(t *testing.T) {
			fixture := newReleasePublicationFixture(t, test.mode, test.boundary)
			output, err := fixture.run(t, "release.sh", "v0.0.2")
			if err == nil || !strings.Contains(output, test.message) || strings.Contains(fixture.calls(t), "gh release ") {
				t.Fatalf("%s must stop before release publication: %v\n%s\ncalls:\n%s", test.boundary, err, output, fixture.calls(t))
			}
		})
	}
}

func TestReleaseRequiresVerifiedSourceAndOnlyInternalPins(t *testing.T) {
	t.Parallel()
	fixture := newScriptFailureFixture(t, "release.sh")
	fixture.env = append(fixture.env, "GOPROXY=off", "GOFLAGS=")
	fixture.writeWorkspace(t, "core", "consumer")
	fixture.write(t, "bin/gh", `#!/usr/bin/env bash
[[ "$*" == "api --hostname github.com repos/fixture/scope/actions/workflows/ci.yml/runs?branch=main&event=push&head_sha=$BASE&per_page=1" ]] || exit 17
printf '{"workflow_runs":[{"path":".github/workflows/ci.yml","repository":{"full_name":"fixture/scope"},"event":"push","head_branch":"main","head_sha":"%s","status":"completed","conclusion":"%s"}]}' "$RUN_SHA" "$RESULT"
`)
	const peer = "module github.com/Tangerg/scope/consumer\n\nrequire github.com/Tangerg/scope/core "
	fixture.write(t, "consumer/go.mod", peer+"v0.0.1\n")
	fixture.write(t, "consumer/go.sum", "github.com/Tangerg/scope/core v0.0.1 h1:old\n")
	fixture.git(t, "init", "-q", "-b", "main")
	fixture.git(t, "add", ".")
	fixture.git(t, "commit", "-qm", "source")
	base, err := exec.Command("git", "-C", fixture.root, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	sha := strings.TrimSpace(string(base))
	fixture.write(t, "consumer/go.mod", peer+"v0.0.2\n")
	fixture.write(t, "consumer/go.sum", "github.com/Tangerg/scope/core v0.0.2 h1:new\n")
	fixture.git(t, "commit", "-qam", "pins")
	verify := func(run, result string, want bool) {
		t.Helper()
		f := fixture
		f.env = append(f.env, "BASE="+sha, "RUN_SHA="+run, "RESULT="+result)
		output, err := f.run(t, "verified-release.sh", "fixture/scope", sha)
		if (err == nil) != want || (want && !strings.HasSuffix(output, "v0.0.2\n")) {
			t.Fatalf("reuse=%t: %v\n%s", want, err, output)
		}
	}
	verify(sha, "success", true)
	verify(sha, "failure", false)
	verify(strings.Repeat("a", 40), "success", false)
	fixture.write(t, ".git/scope-full-check", sha+"\n")
	verify("", "", true)
	for _, change := range []struct{ file, content string }{
		{"consumer/go.mod", peer + "v0.0.2\n\nrequire example.org/external v1.0.0\n"},
		{"consumer/go.sum", "example.org/external v1.0.0 h1:other\n"},
		{"core/value.go", "package core\n"},
		{"scripts/check.sh", "exit 0\n"},
	} {
		fixture.write(t, change.file, change.content)
		fixture.git(t, "add", change.file)
		fixture.git(t, "commit", "-qm", "change "+change.file)
		verify(sha, "success", false)
		fixture.git(t, "revert", "--no-edit", "HEAD")
	}
}

func TestReleaseReusesChecksButNeverSkipsTheFinalPins(t *testing.T) {
	t.Parallel()
	for _, failed := range []bool{false, true} {
		fixture := newReleasePublicationFixture(t, "new", "")
		fixture.write(t, "scripts/verified-release.sh", "#!/usr/bin/env bash\necho v0.0.2\n")
		fixture.write(t, "scripts/check.sh", `#!/usr/bin/env bash
[[ "$CHECK_SCOPE" == release && -z "${FAST+x}${MODULE+x}${GOFLAGS}" ]] || exit 15
echo final-pins >> "$SCRIPT_CALLS"
[[ -z "$SCRIPT_FAILURE" ]]
`)
		if failed {
			fixture.env = append(fixture.env, "SCRIPT_FAILURE=pins")
		}
		output, err := fixture.run(t, "release.sh", "v0.0.2")
		calls := fixture.calls(t)
		if (err != nil) != failed || strings.Count(calls, "final-pins\n") != 1 ||
			strings.Contains(calls, "git push") == failed || strings.Contains(calls, "gh release ") == failed {
			t.Fatalf("pin gate failure=%t: %v\n%s\n%s", failed, err, output, calls)
		}
	}
}

func TestReleaseRequiresFinalDependencyGatesBeforePush(t *testing.T) {
	t.Parallel()
	fixture := newReleasePublicationFixture(t, "new", "final-gates")
	output, err := fixture.run(t, "release.sh", "v0.0.2")
	calls := fixture.calls(t)
	if err == nil || !strings.Contains(output, "final-dependency-gates-failed") ||
		strings.Contains(calls, "git push") || strings.Contains(calls, "gh release ") {
		t.Fatalf("final dependency gates must fail before publishing: %v\n%s\ncalls:\n%s", err, output, calls)
	}
}

func TestReleaseRejectsStaleSourceInEveryExistingModuleTag(t *testing.T) {
	t.Parallel()
	fixture := newReleaseSourceFixture(t, "consumer")
	output, err := fixture.run(t, "release.sh", "v0.0.2")
	if err == nil || !strings.Contains(output, "consumer/v0.0.2 is immutable but its module source changed") ||
		strings.Contains(fixture.calls(t), "git push") || strings.Contains(fixture.calls(t), "repository-gates") {
		t.Fatalf("each existing tag must match the checked module source before publication: %v\n%s\ncalls:\n%s", err, output, fixture.calls(t))
	}
}

func TestReleaseResumesAfterWorkspaceChecksumProjection(t *testing.T) {
	t.Parallel()
	fixture := newReleaseSourceChangeFixture(t, func(t *testing.T, fixture *scriptFailureFixture) {
		t.Helper()
		fixture.write(t, "core/value.go", "package core\nconst Value = 2\n")
	})
	fixture.write(t, "go.work.sum", "example.com/m v1.0.0/go.mod h1:fixture=\n")
	fixture.git(t, "commit", "-q", "-am", "record workspace checksums")
	output, err := fixture.run(t, "release.sh", "v0.0.2")
	if err == nil || !strings.Contains(output, "publication-boundary-reached") || strings.Count(fixture.calls(t), "git push") != 1 {
		t.Fatalf("go.work.sum belongs to no module archive, so it must not invalidate staged tags: %v\n%s\ncalls:\n%s", err, output, fixture.calls(t))
	}
}

func TestReleaseReusedModuleTagDoesNotOwnPeerSources(t *testing.T) {
	t.Parallel()
	fixture := newReleaseSourceFixture(t, "core")
	output, err := fixture.run(t, "release.sh", "v0.0.2")
	if err == nil || !strings.Contains(output, "publication-boundary-reached") ||
		!strings.Contains(fixture.calls(t), "repository-gates") || strings.Count(fixture.calls(t), "git push") != 1 {
		t.Fatalf("unchanged module source must remain reusable after peer source changes: %v\n%s\ncalls:\n%s", err, output, fixture.calls(t))
	}
}

func TestReleaseReusedModuleTagDoesNotOwnNestedSources(t *testing.T) {
	t.Parallel()
	fixture := newReleaseSourceFixture(t, "consumer/child")
	output, err := fixture.run(t, "release.sh", "v0.0.2")
	if err == nil || !strings.Contains(output, "publication-boundary-reached") ||
		!strings.Contains(fixture.calls(t), "repository-gates") || strings.Count(fixture.calls(t), "git push") != 1 {
		t.Fatalf("a nested module must own its source independently of its parent's tag: %v\n%s\ncalls:\n%s", err, output, fixture.calls(t))
	}
}

func TestReleaseReusedModuleTagDoesNotOwnNestedBoundaries(t *testing.T) {
	t.Parallel()
	fixture := newReleaseSourceChangeFixture(t, func(t *testing.T, fixture *scriptFailureFixture) {
		t.Helper()
		fixture.write(t, "consumer/child/grandchild/go.mod", "module github.com/Tangerg/scope/consumer/child/grandchild\n")
		fixture.env = append(fixture.env,
			`SCRIPT_WORKSPACE_JSON={"Use":[{"DiskPath":"./core"},{"DiskPath":"./consumer"},{"DiskPath":"./consumer/child"},{"DiskPath":"./consumer/child/grandchild"}]}`,
		)
	})
	output, err := fixture.run(t, "release.sh", "v0.0.2")
	if err == nil || !strings.Contains(output, "publication-boundary-reached") ||
		!strings.Contains(fixture.calls(t), "repository-gates") || strings.Count(fixture.calls(t), "git push") != 1 {
		t.Fatalf("boundary changes inside a stable child must not invalidate its parent's tag: %v\n%s\ncalls:\n%s", err, output, fixture.calls(t))
	}
}

func TestReleaseRejectsChangedNestedModuleBoundaries(t *testing.T) {
	t.Parallel()
	for _, test := range []struct {
		name   string
		change func(*testing.T, *scriptFailureFixture)
	}{
		{
			name: "added",
			change: func(t *testing.T, fixture *scriptFailureFixture) {
				t.Helper()
				fixture.write(t, "consumer/added/go.mod", "module github.com/Tangerg/scope/consumer/added\n")
				fixture.writeWorkspace(t, "core", "consumer", "consumer/child", "consumer/added")
			},
		},
		{
			name: "deleted",
			change: func(t *testing.T, fixture *scriptFailureFixture) {
				t.Helper()
				if err := os.Remove(filepath.Join(fixture.root, "consumer", "child", "go.mod")); err != nil {
					t.Fatal(err)
				}
				fixture.writeWorkspace(t, "core", "consumer")
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			fixture := newReleaseSourceChangeFixture(t, test.change)
			output, err := fixture.run(t, "release.sh", "v0.0.2")
			if err == nil || !strings.Contains(output, "consumer/v0.0.2 is immutable but its module boundary changed") ||
				strings.Contains(fixture.calls(t), "git push") || strings.Contains(fixture.calls(t), "repository-gates") {
				t.Fatalf("changed module boundaries must stop tag reuse before publication: %v\n%s\ncalls:\n%s", err, output, fixture.calls(t))
			}
		})
	}
}

func newReleaseSourceFixture(t *testing.T, changedModule string) scriptFailureFixture {
	t.Helper()
	return newReleaseSourceChangeFixture(t, func(t *testing.T, fixture *scriptFailureFixture) {
		t.Helper()
		fixture.write(t, changedModule+"/value.go", "package "+filepath.Base(changedModule)+"\nconst Value = 2\n")
	})
}

func newReleaseSourceChangeFixture(t *testing.T, change func(*testing.T, *scriptFailureFixture)) scriptFailureFixture {
	t.Helper()
	fixture := newReleasePublicationFixture(t, "new", "")
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	fixture.env = append(fixture.env,
		"SCRIPT_REAL_GIT="+realGit,
		"GIT_COMMITTER_NAME=test",
		"GIT_COMMITTER_EMAIL=test@example.com",
	)
	// The current workspace is fixture input. The tag comparison exercises
	// changes to module boundaries inside the candidate archive.
	fixture.write(t, ".gitignore", "/calls\n/cache/\n/go.work\n")
	fixture.writeWorkspace(t, "core", "consumer", "consumer/child")
	fixture.write(t, "core/value.go", "package core\nconst Value = 1\n")
	fixture.write(t, "consumer/value.go", "package consumer\nconst Value = 1\n")
	fixture.write(t, "consumer/child/go.mod", "module github.com/Tangerg/scope/consumer/child\n")
	fixture.write(t, "consumer/child/value.go", "package child\nconst Value = 1\n")
	fixture.write(t, "bin/git", `#!/usr/bin/env bash
set -euo pipefail
printf 'git %s\n' "$*" >> "$SCRIPT_CALLS"
case "$*" in
  'fetch --prune --tags origin'|'ls-remote --tags origin') exit 0 ;;
  'push '*) echo publication-boundary-reached >&2; exit 42 ;;
esac
exec "$SCRIPT_REAL_GIT" "$@"
`)
	fixture.git(t, "init", "-q", "-b", "main")
	fixture.git(t, "remote", "add", "origin", "https://github.com/fixture/scope.git")
	fixture.git(t, "add", ".")
	fixture.git(t, "commit", "-q", "-m", "old consumer source")
	fixture.git(t, "tag", "-a", "consumer/v0.0.2", "-m", "old consumer source")
	change(t, &fixture)
	fixture.git(t, "add", ".")
	fixture.git(t, "commit", "-q", "-m", "current source")
	fixture.git(t, "tag", "-a", "core/v0.0.2", "-m", "current core source")
	fixture.git(t, "tag", "-a", "consumer/child/v0.0.2", "-m", "current child source")
	fixture.git(t, "update-ref", "refs/remotes/origin/main", "HEAD")
	return fixture
}

func TestReleaseClearsDevelopmentGateSelectors(t *testing.T) {
	t.Parallel()
	fixture := newReleasePublicationFixture(t, "new", "")
	fixture.env = append(fixture.env, "MODULE=core", "FAST=1", "CHECK_SCOPE=module", "GOFLAGS=-run=^$ -skip=.")
	fixture.write(t, "scripts/check.sh", `#!/usr/bin/env bash
echo repository-gates >> "$SCRIPT_CALLS"
if [[ -n "${MODULE+x}${FAST+x}${CHECK_SCOPE+x}" ]]; then
  printf 'release-gates-inherited-selectors MODULE=%s FAST=%s CHECK_SCOPE=%s\n' "${MODULE-}" "${FAST-}" "${CHECK_SCOPE-}" >&2
  exit 23
fi
if [[ "${GOFLAGS-unset}" != "" ]]; then
  echo release-gates-inherited-go-flags >&2
  exit 23
fi
echo complete-gate-environment >> "$SCRIPT_CALLS"
`)
	output, err := fixture.run(t, "release.sh", "v0.0.2")
	if err != nil || strings.Count(fixture.calls(t), "complete-gate-environment\n") != 1 {
		t.Fatalf("release must always invoke the complete gate scope: %v\n%s\ncalls:\n%s", err, output, fixture.calls(t))
	}
}

func TestReleaseRunsTestsDespitePersistedGoFlags(t *testing.T) {
	t.Parallel()
	realGo, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	fixture := newReleasePublicationFixture(t, "new", "")
	fixture.write(t, "go.env", "GOFLAGS=-run=^$ -skip=.\n")
	fixture.env = append(fixture.env,
		"GOENV="+filepath.Join(fixture.root, "go.env"),
		"GOFLAGS=",
		"SCRIPT_REAL_GO="+realGo,
	)
	fixture.write(t, "gate-fixture/go.mod", "module example.com/release-gate\n\ngo 1.24.0\n")
	fixture.write(t, "gate-fixture/sentinel_test.go", `package releasegate

import "testing"

func TestReleaseSentinel(t *testing.T) {
	t.Fatal("release-sentinel-failure")
}
`)
	fixture.write(t, "scripts/check.sh", `#!/usr/bin/env bash
set -euo pipefail
env GOWORK=off "$SCRIPT_REAL_GO" -C "$SCRIPT_ROOT/gate-fixture" test -count=1 ./...
`)
	output, err := fixture.run(t, "release.sh", "v0.0.2")
	if err == nil || !strings.Contains(output, "release-sentinel-failure") {
		t.Fatalf("persisted flags suppressed a failing release test: %v\n%s", err, output)
	}
	calls := fixture.calls(t)
	if strings.Contains(calls, "git push") || strings.Contains(calls, "gh release create") {
		t.Fatalf("release published after a failing test:\n%s", calls)
	}
}

func TestReleasePreservesGitHubPublicationFailures(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"new", "resume", "existing"} {
		t.Run(mode, func(t *testing.T) {
			fixture := newReleasePublicationFixture(t, mode, "release-write")
			output, err := fixture.run(t, "release.sh", "v0.0.2")
			if err == nil || !strings.Contains(output, "release-write-failed") ||
				strings.Contains(output, "release: published") || strings.Contains(output, "release: refreshed") {
				t.Fatalf("failed GitHub publication must remain a release failure: %v\n%s", err, output)
			}
		})
	}
}

func newReleasePublicationFixture(t *testing.T, mode, boundary string) scriptFailureFixture {
	t.Helper()
	fixture := newScriptFailureFixture(t, "release.sh")
	fixture.write(t, "cache/borrowed", "preserve")
	fixture.env = append(fixture.env,
		"SCRIPT_MODE="+mode, "SCRIPT_FAILURE="+boundary,
		"GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=url.file:///ambient/.insteadOf",
		"GIT_CONFIG_VALUE_0=https://github.com/Tangerg/scope",
		"GONOPROXY=github.com/Tangerg/scope",
		"GONOSUMDB=github.com/Tangerg/scope",
		"GOPRIVATE=github.com/Tangerg/scope",
	)
	fixture.writeWorkspace(t, "core", "consumer")
	fixture.write(t, "consumer/go.mod", "module github.com/Tangerg/scope/consumer\n\nrequire github.com/Tangerg/scope/core v0.0.1\n")
	fixture.write(t, "go.work.sum", "")
	fixture.write(t, "scripts/check.sh", `#!/usr/bin/env bash
echo repository-gates >> "$SCRIPT_CALLS"
if [[ $# -eq 0 && ! "$GOWORK" -ef "$SCRIPT_ROOT/go.work" ]]; then
  echo final-checks-missing-workspace >&2
  exit 23
fi
if [[ $# -eq 0 && "$SCRIPT_FAILURE" == final-gates ]]; then
  echo final-dependency-gates-failed >&2
  exit 23
fi
`)
	fixture.write(t, "bin/go", `#!/usr/bin/env bash
set -euo pipefail
printf 'go %s\n' "$*" >> "$SCRIPT_CALLS"
if [[ "$1" == -C && "${3:-}" == run && "${5:-}" == release-* ]]; then
  exec env GOPROXY=off "$SCRIPT_REAL_GO" "$@"
fi
case "$*" in
  'env GOMODCACHE') echo "$SCRIPT_ROOT/cache" ;;
  'env GOPROXY') echo off ;;
  *'mod edit -require='*|*'mod tidy'|*'mod tidy -diff'|*'test -run ^$ ./...') ;;
  'list -m all')
    [[ "$GOWORK" -ef "$SCRIPT_ROOT/go.work" ]] || { echo workspace-checksums-outside-workspace >&2; exit 42; }
    ;;
  'clean -modcache') printf 'cleanup-cache %s\n' "$GOMODCACHE" >> "$SCRIPT_CALLS" ;;
  'mod download -json '*)
    sum=fixture
    manifest=fixture
    mkdir -p "$GOMODCACHE"
    if [[ "$GOMODCACHE" == */published-modcache ]]; then
      [[ -z "${GIT_CONFIG_VALUE_0:-}" ]] || { echo published-download-used-local-source >&2; exit 42; }
      [[ -z "${GIT_CONFIG_COUNT:-}${GIT_CONFIG_KEY_0:-}${GONOPROXY:-}${GONOSUMDB:-}${GOPRIVATE:-}" &&
         "$GOPROXY" == https://proxy.golang.org && "$GOSUMDB" == sum.golang.org ]] ||
        { echo published-download-missing-public-boundary >&2; exit 42; }
      printf 'public-download %s\n' "$4" >> "$SCRIPT_CALLS"
      if [[ "$SCRIPT_FAILURE" == public-download ]]; then echo published-download-failed >&2; exit 23; fi
      if [[ "$SCRIPT_FAILURE" == public-download-json ]]; then
        echo '{"Error":"public-download-json-failed"}'
        exit 23
      fi
      if [[ "$SCRIPT_FAILURE" == archive-mismatch ]]; then sum=different; fi
      if [[ "$SCRIPT_FAILURE" == manifest-mismatch && "$4" == */consumer@* ]]; then manifest=different; fi
    else
      printf 'staged-cache %s\n' "$GOMODCACHE" >> "$SCRIPT_CALLS"
    fi
    printf '{"Path":"%s","Version":"%s","Sum":"%s","GoModSum":"%s"}\n' "${4%@*}" "${4##*@}" "$sum" "$manifest"
    ;;
  *) echo "unexpected-go:$*" >&2; exit 42 ;;
esac
`)
	fixture.write(t, "bin/git", `#!/usr/bin/env bash
set -euo pipefail
printf 'git %s\n' "$*" >> "$SCRIPT_CALLS"
commit_for() {
  if [[ "$1" == core/* ]]; then echo 1111111111111111111111111111111111111111
  else echo 2222222222222222222222222222222222222222; fi
}
object_for() {
  if [[ "$1" == core/* ]]; then echo aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
  else echo bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb; fi
}
case "$*" in
  'branch --show-current') echo main ;;
  'remote get-url --all origin')
    echo https://github.com/Fixture/scope.git
    if [[ "$SCRIPT_FAILURE" == multiple-fetch-urls ]]; then echo https://github.com/upstream/scope.git; fi
    ;;
  'remote get-url --push --all origin')
    if [[ "$SCRIPT_FAILURE" == multiple-push-urls ]]; then echo git@github.com:another/scope.git; fi
    if [[ "$SCRIPT_FAILURE" == different-push-repository ]]; then echo git@github.com:upstream/scope.git
    else echo git@github.com:fixture/scope.git; fi
    ;;
  'status --porcelain'|'fetch --prune --tags origin'|'merge-base --is-ancestor '*|'diff --cached --quiet'|'diff --quiet '*|'add -- '*) ;;
  'rev-parse origin/main') echo 2222222222222222222222222222222222222222 ;;
  'tag --list '*) printf '%s/v0.0.1\n' "${3%%/*}" ;;
  'rev-parse -q --verify refs/tags/'*)
    tag=${4#refs/tags/}
    [[ "$SCRIPT_MODE" != new || -f "$SCRIPT_ROOT/tag-${tag%%/*}" ]] || exit 1
    object_for "$tag"
    ;;
  'cat-file -t '*) echo tag ;;
  'rev-parse '*) object_for "$2" ;;
  'rev-list -n 1 '*) commit_for "$4" ;;
  'tag -a '*) touch "$SCRIPT_ROOT/tag-${3%%/*}" ;;
  'push --atomic origin refs/heads/main:refs/heads/main'*)
    shift 4
    for ref in "$@"; do
      tag=${ref#refs/tags/}
      touch "$SCRIPT_ROOT/remote-${tag%%/*}"
    done
    ;;
  'ls-remote --tags origin refs/tags/'*)
    tag=${4#refs/tags/}
    printf '%s\t%s\n' "$(commit_for "$tag")" "$4"
    ;;
  'ls-remote --tags origin')
    count=0
    if [[ -f "$SCRIPT_ROOT/remote-count" ]]; then read -r count < "$SCRIPT_ROOT/remote-count"; fi
    count=$((count+1))
    echo "$count" > "$SCRIPT_ROOT/remote-count"
    for module in core consumer; do
      [[ "$SCRIPT_MODE" != new || -f "$SCRIPT_ROOT/remote-$module" ]] || continue
      tag=$module/v0.0.2
      commit=$(commit_for "$tag")
      if [[ "$SCRIPT_FAILURE" == remote-mismatch && "$count" -gt 1 && "$module" == core ]]; then
        commit=3333333333333333333333333333333333333333
      fi
      printf '%s\trefs/tags/%s\n%s\trefs/tags/%s^{}\n' "$(object_for "$tag")" "$tag" "$commit" "$tag"
    done
    ;;
  *) echo "unexpected-git:$*" >&2; exit 42 ;;
esac
`)
	fixture.write(t, "bin/gh", `#!/usr/bin/env bash
set -euo pipefail
printf 'gh %s\n' "$*" >> "$SCRIPT_CALLS"
case "$*" in
  'repo view https://github.com/fixture/scope --json nameWithOwner')
    if [[ "$SCRIPT_FAILURE" == repository-lookup ]]; then echo repository-lookup-failed >&2; exit 23; fi
    echo '{"nameWithOwner":"fixture/scope"}'
    ;;
  'api --hostname github.com --paginate repos/fixture/scope/releases?per_page=100')
    echo '[]'
    if [[ "$SCRIPT_FAILURE" == release-list ]]; then echo release-list-failed >&2; exit 23; fi
    if [[ "$SCRIPT_FAILURE" == invalid-list ]]; then echo '{}'; fi
    if [[ "$SCRIPT_MODE" == existing ]]; then echo '[{"tag_name":"core/v0.0.2"}]'; fi
    ;;
  'release create '*|'release edit '*)
    if [[ "$SCRIPT_FAILURE" == release-write ]]; then echo release-write-failed >&2; exit 23; fi
    while (( $# > 0 )); do
      if [[ "$1" == --notes-file ]]; then cp "$2" "$SCRIPT_ROOT/published-notes"; break; fi
      shift
    done
    ;;
  *) echo "unexpected-gh:$*" >&2; exit 42 ;;
esac
`)
	return fixture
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
