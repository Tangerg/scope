package skills

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	toolcontract "github.com/Tangerg/scope/core/tool"
	skillsrc "github.com/Tangerg/scope/skills"
)

type panicSource struct{}

func (*panicSource) List(context.Context) ([]skillsrc.Summary, error) {
	panic("typed-nil source was used")
}

func (*panicSource) Load(context.Context, string) (*skillsrc.Skill, error) {
	panic("typed-nil source was used")
}

func (*panicSource) OpenResource(context.Context, string, string) (fs.File, error) {
	panic("typed-nil source was used")
}

func newToolFS(t *testing.T) skillsrc.ResourceSource {
	t.Helper()
	return directoryRepository(t, fstest.MapFS{
		"pdf-processing/SKILL.md":                {Data: []byte("---\nname: pdf-processing\ndescription: Handle PDFs.\n---\n# PDF\nDo the thing. See references/REFERENCE.md. This deliberately long instruction body verifies model-facing output limits.")},
		"pdf-processing/references/REFERENCE.md": {Data: []byte("detailed reference")},
		"pdf-processing/references/LONG.md":      {Data: []byte(strings.Repeat("reference ", 20))},
		"data-analysis/SKILL.md":                 {Data: []byte("---\nname: data-analysis\ndescription: Analyze data.\n---\nanalysis body")},
	})
}

func directoryRepository(t testing.TB, files fs.FS) *skillsrc.Repository {
	t.Helper()
	directory := t.TempDir()
	if err := os.CopyFS(directory, files); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := root.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	repository, err := skillsrc.NewDirectoryRepository(root, skillsrc.RepositoryConfig{})
	if err != nil {
		t.Fatal(err)
	}
	return repository
}

func newTools(t *testing.T) map[string]toolcontract.Tool {
	return newToolsWithConfig(t, Config{})
}

func newToolsWithConfig(t *testing.T, config Config) map[string]toolcontract.Tool {
	t.Helper()
	return toolsForSource(t, newToolFS(t), config)
}

func toolsForSource(t *testing.T, source Source, config Config) map[string]toolcontract.Tool {
	t.Helper()
	built, err := NewTools(source, config)
	if err != nil {
		t.Fatalf("NewTools: %v", err)
	}
	tools := make(map[string]toolcontract.Tool, len(built))
	for _, candidate := range built {
		tools[candidate.Definition().Name] = candidate
	}
	return tools
}

func TestNewToolsRejectsNilSource(t *testing.T) {
	var typedNil *panicSource
	for _, source := range []Source{nil, typedNil} {
		if _, err := NewTools(source, Config{}); !errors.Is(err, skillsrc.ErrNilSource) {
			t.Errorf("err = %v, want ErrNilSource", err)
		}
	}
}

func TestNewToolsBuildsOneStrictContractPerAction(t *testing.T) {
	tools := newTools(t)
	for _, name := range []string{"list_skills", "load_skill", "read_skill_resource"} {
		if tools[name] == nil {
			t.Errorf("missing %s: %v", name, tools)
		}
	}
	if len(tools) != 3 {
		t.Fatalf("tool names = %v, want exactly three", tools)
	}
	for name, candidate := range tools {
		if _, err := invokeTestTool(t.Context(), candidate, `{"op":"list"}`); err == nil {
			t.Errorf("%s accepted removed op argument", name)
		}
	}
}

func TestListSkills(t *testing.T) {
	output, err := invokeTestTool(t.Context(), newTools(t)["list_skills"], `{}`)
	if err != nil {
		t.Fatalf("list_skills: %v", err)
	}
	out := testOutputText(output)
	if !strings.Contains(out, `"name":"pdf-processing"`) || !strings.Contains(out, `"name":"data-analysis"`) {
		t.Errorf("list output missing skills:\n%s", out)
	}
}

func TestLoadSkill(t *testing.T) {
	output, err := invokeTestTool(t.Context(), newTools(t)["load_skill"], `{"name":"pdf-processing"}`)
	if err != nil {
		t.Fatalf("load_skill: %v", err)
	}
	out := testOutputText(output)
	if !strings.Contains(out, "Do the thing") {
		t.Errorf("load output missing instruction body:\n%s", out)
	}
}

func TestLoadSkillAcceptsFenceInsideYAMLBlockScalar(t *testing.T) {
	const instructions = "\n    printf 'first'\n\tprintf 'second'\nline with hard break  \nnext line\n\n"
	repository := directoryRepository(t, fstest.MapFS{
		"formatting/SKILL.md": {Data: []byte("---\nname: formatting\ndescription: |\n  Before\n  ---\n  After\n---\n" + instructions)},
	})
	built, err := NewTools(repository, Config{})
	if err != nil {
		t.Fatal(err)
	}
	for _, executable := range built {
		if executable.Definition().Name != "load_skill" {
			continue
		}
		output, err := invokeTestTool(t.Context(), executable, `{"name":"formatting"}`)
		if err != nil {
			t.Fatal(err)
		}
		var page TextPage
		if err := jsonv2.Unmarshal([]byte(testOutputText(output)), &page); err != nil {
			t.Fatal(err)
		}
		if page.Content != instructions || page.NextCursor != nil {
			t.Fatalf("load_skill = %#v, want complete instructions %q", page, instructions)
		}
		return
	}
	t.Fatal("load_skill tool is missing")
}

func TestReadSkillResource(t *testing.T) {
	output, err := invokeTestTool(t.Context(), newTools(t)["read_skill_resource"], `{"name":"pdf-processing","path":"references/REFERENCE.md"}`)
	if err != nil {
		t.Fatalf("read_skill_resource: %v", err)
	}
	out := testOutputText(output)
	var page TextPage
	if err := jsonv2.Unmarshal([]byte(out), &page); err != nil {
		t.Fatal(err)
	}
	if page.Content != "detailed reference" || page.NextCursor != nil {
		t.Errorf("resource content = %q", out)
	}
}

func TestNewToolsRejectsOutputLimitTooSmallForItsEnvelope(t *testing.T) {
	for _, maxOutputBytes := range []int64{minimumMaxOutputBytes - 1, maximumMaxOutputBytes + 1} {
		if _, err := NewTools(newToolFS(t), Config{MaxOutputBytes: maxOutputBytes}); !errors.Is(err, skillsrc.ErrInvalidLimit) {
			t.Fatalf("NewTools(%d) error = %v, want ErrInvalidLimit", maxOutputBytes, err)
		}
	}
}

func TestReadSkillResourceRejectsInadmissibleRequestAsDefiniteFailure(t *testing.T) {
	// panicSource panics on any I/O, proving admission runs before the source is
	// touched. Both requests pass schema admission but fail the name/path rules.
	built, err := NewTools(&panicSource{}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	var readResource toolcontract.Tool
	for _, candidate := range built {
		if candidate.Definition().Name == "read_skill_resource" {
			readResource = candidate
		}
	}
	for _, arguments := range []string{
		`{"name":"pdf-processing","path":"../escape.md"}`,
		`{"name":"Bad Name","path":"ok.md"}`,
	} {
		_, callErr := invokeTestTool(t.Context(), readResource, arguments)
		failure, ok := toolcontract.ClassifyFailure(callErr)
		if !ok || failure.Kind() != toolcontract.FailureKindFailed {
			t.Fatalf("args %s: err = %v, want FailureKindFailed", arguments, callErr)
		}
	}
}

func TestMalformedPageCursorIsRejectedBeforeSourceAccess(t *testing.T) {
	tools := toolsForSource(t, &panicSource{}, Config{})
	cursor := `"cursor":{"offset":1,"snapshot":"` + strings.Repeat("z", snapshotHexLength) + `"}`
	for _, test := range []struct{ name, arguments string }{
		{"list_skills", "{" + cursor + "}"},
		{"load_skill", `{"name":"guide",` + cursor + "}"},
		{"read_skill_resource", `{"name":"guide","path":"guide.txt",` + cursor + "}"},
	} {
		_, err := invokeTestTool(t.Context(), tools[test.name], test.arguments)
		failure, ok := toolcontract.ClassifyFailure(err)
		if !ok || failure.Kind() != toolcontract.FailureKindFailed || !errors.Is(failure.Cause(), ErrInvalidCursor) {
			t.Fatalf("%s: %v, want definite invalid cursor failure", test.name, err)
		}
	}
}

func TestLoadSkillRejectsInadmissibleNameAsDefiniteFailure(t *testing.T) {
	// panicSource panics on any I/O, proving the name rule runs before the source
	// is touched. "Bad Name" clears schema admission but fails ValidateName.
	built, err := NewTools(&panicSource{}, Config{})
	if err != nil {
		t.Fatal(err)
	}
	var load toolcontract.Tool
	for _, candidate := range built {
		if candidate.Definition().Name == "load_skill" {
			load = candidate
		}
	}
	_, callErr := invokeTestTool(t.Context(), load, `{"name":"Bad Name"}`)
	failure, ok := toolcontract.ClassifyFailure(callErr)
	if !ok || failure.Kind() != toolcontract.FailureKindFailed || !errors.Is(failure.Cause(), skillsrc.ErrNameInvalid) {
		t.Fatalf("err = %v, want FailureKindFailed wrapping ErrNameInvalid", callErr)
	}
}

func TestSkillToolsRejectMissingArguments(t *testing.T) {
	tools := newTools(t)
	for _, test := range []struct {
		name      string
		arguments string
	}{
		{"load_skill", `{}`},
		{"load_skill", `{"name":""}`},
		{"read_skill_resource", `{"name":"pdf-processing"}`},
		{"read_skill_resource", `{"name":"pdf-processing","path":""}`},
	} {
		if _, err := invokeTestTool(t.Context(), tools[test.name], test.arguments); err == nil {
			t.Errorf("%s accepted %s", test.name, test.arguments)
		}
	}
}

type returnedSkillSource struct {
	Source
	skill *skillsrc.Skill
}

func (r returnedSkillSource) Load(context.Context, string) (*skillsrc.Skill, error) {
	return r.skill, nil
}

func TestLoadSkillRejectsInvalidSourceResults(t *testing.T) {
	for _, tc := range []struct {
		name  string
		skill *skillsrc.Skill
		want  error
	}{
		{"nil", nil, skillsrc.ErrNilSkill},
		{"wrong bundle", &skillsrc.Skill{Frontmatter: skillsrc.Frontmatter{Name: "other", Description: "Other."}, Instructions: "private instruction"}, skillsrc.ErrNameMismatch},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := toolsForSource(t, returnedSkillSource{Source: newToolFS(t), skill: tc.skill}, Config{})
			out, err := invokeTestTool(t.Context(), tools["load_skill"], `{"name":"guide"}`)
			failure, definite := toolcontract.ClassifyFailure(err)
			if !definite || !errors.Is(failure.Cause(), tc.want) || testOutputText(out) != "" {
				t.Fatalf("output=%q error=%v, want no instructions and %v", testOutputText(out), err, tc.want)
			}
		})
	}
}

type invalidListing struct{ Source }

func (i invalidListing) List(context.Context) ([]skillsrc.Summary, error) {
	return []skillsrc.Summary{{Name: "valid", Description: "Visible."}, {Name: "Invalid Name", Description: "Invalid."}}, nil
}

func TestListSkillsRejectsInvalidSourceBeforePagination(t *testing.T) {
	tools := toolsForSource(t, invalidListing{newToolFS(t)}, Config{})
	out, err := invokeTestTool(t.Context(), tools["list_skills"], `{}`)
	failure, definite := toolcontract.ClassifyFailure(err)
	if !definite || !errors.Is(failure.Cause(), skillsrc.ErrNameInvalid) || testOutputText(out) != "" {
		t.Fatalf("output=%q error=%v", testOutputText(out), err)
	}
}

func TestMissingSkillOrResourceTellsTheModelWhatIsAbsent(t *testing.T) {
	tools := newTools(t)
	for _, test := range []struct {
		tool, arguments, want string
	}{
		{"load_skill", `{"name":"absent"}`, `skill "absent" does not exist; call list_skills for the available skills`},
		{"read_skill_resource", `{"name":"absent","path":"references/REFERENCE.md"}`, `skill "absent" does not exist; call list_skills for the available skills`},
		{"read_skill_resource", `{"name":"pdf-processing","path":"references/MISSING.md"}`, `resource "references/MISSING.md" does not exist in skill "pdf-processing"`},
	} {
		_, err := invokeTestTool(t.Context(), tools[test.tool], test.arguments)
		failure, definite := toolcontract.ClassifyFailure(err)
		if !definite {
			t.Fatalf("%s %s left an unresolved effect: %v", test.tool, test.arguments, err)
		}
		if got := testOutputText(failure.Output()); got != test.want {
			t.Fatalf("%s %s = %q, want %q", test.tool, test.arguments, got, test.want)
		}
	}
}
