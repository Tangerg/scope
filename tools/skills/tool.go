package skills

import (
	"cmp"
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"unicode/utf8"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/tool"
	"github.com/Tangerg/scope/skills"
)

type ListSkillsRequest struct {
	Cursor *Cursor `json:"cursor,omitzero" jsonschema_description:"Echo next_cursor from the preceding page; omit to start a new listing."`
}

type LoadSkillRequest struct {
	Cursor *Cursor `json:"cursor,omitzero" jsonschema_description:"Echo next_cursor to continue this exact skill; omit to start."`
	Name   string  `json:"name" jsonschema:"minLength=1" jsonschema_description:"Exact name of the selected skill."`
}

type ReadSkillResourceRequest struct {
	Cursor *Cursor `json:"cursor,omitzero" jsonschema_description:"Echo next_cursor to continue this exact resource; omit to start."`
	Name   string  `json:"name" jsonschema:"minLength=1" jsonschema_description:"Exact name of the skill whose instructions referenced the resource."`
	Path   string  `json:"path" jsonschema:"minLength=1" jsonschema_description:"Resource path relative to the skill directory, such as references/REFERENCE.md or scripts/run.py."`
}

type toolSet struct {
	source           Source
	maxOutputBytes   int64
	maxResourceBytes int64
}

const (
	listSkillsToolName        = "list_skills"
	loadSkillToolName         = "load_skill"
	readSkillResourceToolName = "read_skill_resource"

	DefaultMaxOutputBytes = int64(256 * 1024)
	minimumMaxOutputBytes = int64(160)
	maximumMaxOutputBytes = int64(^uint(0)>>1) - 1
)

// Config limits what the tools return. MaxOutputBytes limits the JSON of one
// page. MaxResourceBytes limits a file, and a larger file is an error. Zero
// selects [DefaultMaxOutputBytes] and [skills.DefaultMaxResourceBytes].
type Config struct {
	MaxOutputBytes   int64
	MaxResourceBytes int64
}

// Source holds the skills. List and Load keep the contracts of
// [skills.Source].
type Source interface {
	skills.ResourceOpener
	List(ctx context.Context) ([]skills.Summary, error)
	Load(ctx context.Context, name string) (*skills.Skill, error)
}

func NewTools(source Source, config Config) ([]tool.Tool, error) {
	if lo.IsNil(source) {
		return nil, skills.ErrNilSource
	}
	maxOutputBytes := cmp.Or(config.MaxOutputBytes, DefaultMaxOutputBytes)
	if maxOutputBytes < minimumMaxOutputBytes || maxOutputBytes > maximumMaxOutputBytes {
		return nil, fmt.Errorf(
			"%w: maximum output bytes must be between %d and %d",
			skills.ErrInvalidLimit,
			minimumMaxOutputBytes,
			maximumMaxOutputBytes,
		)
	}
	maxResourceBytes := cmp.Or(config.MaxResourceBytes, skills.DefaultMaxResourceBytes)
	if maxResourceBytes < 1 || maxResourceBytes > maximumMaxOutputBytes {
		return nil, fmt.Errorf("%w: maximum resource bytes must be positive and safely bounded", skills.ErrInvalidLimit)
	}
	set := &toolSet{source: source, maxOutputBytes: maxOutputBytes, maxResourceBytes: maxResourceBytes}
	list, err := tool.NewFunc(
		tool.FuncConfig{
			Name:   listSkillsToolName,
			Effect: tool.EffectSafe,
			Description: "List a page of visible skill names and descriptions. Echo next_cursor until absent to finish discovery. " +
				"Use this when a relevant skill may exist but its exact name is unknown. Load a matching skill with " + loadSkillToolName + " before following it.",
		},
		set.list,
	)
	if err != nil {
		return nil, fmt.Errorf("skills: build %s: %w", listSkillsToolName, err)
	}
	load, err := tool.NewFunc(
		tool.FuncConfig{
			Name:   loadSkillToolName,
			Effect: tool.EffectSafe,
			Description: "Read instructions for one exact skill name. Echo next_cursor until absent and concatenate content before following the instructions. Call this when the task matches that skill's description, " +
				"then follow the returned instructions. Use " + readSkillResourceToolName + " only for a bundled file referenced by those instructions.",
		},
		set.load,
	)
	if err != nil {
		return nil, fmt.Errorf("skills: build %s: %w", loadSkillToolName, err)
	}
	readResource, err := tool.NewFunc(
		tool.FuncConfig{
			Name:   readSkillResourceToolName,
			Effect: tool.EffectSafe,
			Description: "Read a page of one bundled resource referenced by a loaded skill. Echo next_cursor until absent and concatenate content to read the complete file. The path is relative to that skill's directory. " +
				"This returns the resource as UTF-8 text only and never executes scripts; a resource that is not valid UTF-8 is rejected rather than returned as binary.",
		},
		set.readResource,
	)
	if err != nil {
		return nil, fmt.Errorf("skills: build %s: %w", readSkillResourceToolName, err)
	}
	return []tool.Tool{list, load, readResource}, nil
}

func (t *toolSet) list(ctx context.Context, request ListSkillsRequest) (ListPage, error) {
	if err := request.Cursor.validate(); err != nil {
		return ListPage{}, inputFailure(err)
	}
	summaries, err := t.source.List(ctx)
	if err != nil {
		return ListPage{}, err
	}
	for _, summary := range summaries {
		if err = summary.Validate(); err != nil {
			return ListPage{}, fmt.Errorf("%w: %w", skills.ErrInvalidSkill, err)
		}
	}
	encoded, err := jsonv2.Marshal(summaries)
	if err != nil {
		return ListPage{}, err
	}
	snapshot := listSnapshot(encoded)
	start, err := request.Cursor.start(snapshot, len(summaries))
	if err != nil {
		return ListPage{}, inputFailure(err)
	}
	page, err := boundedPage(len(summaries)-start, t.maxOutputBytes, func(count int) ListPage {
		end := start + count
		page := ListPage{Skills: summaries[start:end]}
		if end < len(summaries) {
			page.NextCursor = &Cursor{Offset: end, Snapshot: snapshot}
		}
		return page
	})
	if err != nil {
		return ListPage{}, inputFailure(err)
	}
	return page, nil
}

func (t *toolSet) load(ctx context.Context, request LoadSkillRequest) (TextPage, error) {
	if err := skills.ValidateName(request.Name); err != nil {
		return TextPage{}, inputFailure(err)
	}
	if err := request.Cursor.validate(); err != nil {
		return TextPage{}, inputFailure(err)
	}
	skill, err := t.source.Load(ctx, request.Name)
	if err != nil {
		return TextPage{}, sourceFailure(request.Name, "", err)
	}
	if err = skill.ValidateFor(request.Name); err != nil {
		return TextPage{}, err
	}
	page, err := textPage(request.Name, "", skill.Instructions, request.Cursor, t.maxOutputBytes)
	if err != nil {
		return TextPage{}, inputFailure(err)
	}
	return page, nil
}

func (t *toolSet) readResource(ctx context.Context, request ReadSkillResourceRequest) (TextPage, error) {
	if err := skills.ValidateResourceRequest(request.Name, request.Path); err != nil {
		return TextPage{}, inputFailure(err)
	}
	if err := request.Cursor.validate(); err != nil {
		return TextPage{}, inputFailure(err)
	}
	data, truncated, err := skills.ReadResource(ctx, t.source, request.Name, request.Path, t.maxResourceBytes)
	if err != nil {
		return TextPage{}, sourceFailure(request.Name, request.Path, err)
	}
	if truncated {
		return TextPage{}, inputFailure(fmt.Errorf("%w: resource exceeds %d bytes", skills.ErrContentTooLarge, t.maxResourceBytes))
	}
	if !utf8.Valid(data) {
		return TextPage{}, inputFailure(fmt.Errorf("%w: content must be valid UTF-8", skills.ErrInvalidSkill))
	}
	page, err := textPage(request.Name, request.Path, string(data), request.Cursor, t.maxOutputBytes)
	if err != nil {
		return TextPage{}, inputFailure(err)
	}
	return page, nil
}

func sourceFailure(name, path string, err error) error {
	var reason string
	switch {
	case errors.Is(err, skills.ErrSkillNotFound):
		reason = fmt.Sprintf("skill %q does not exist; call %s for the available skills", name, listSkillsToolName)
	case path != "" && errors.Is(err, fs.ErrNotExist):
		reason = fmt.Sprintf("resource %q does not exist in skill %q", path, name)
	default:
		return err
	}
	failure, buildErr := tool.NewFailure(tool.FailureConfig{
		Kind: tool.FailureKindFailed, Cause: err, Output: tool.NewTextOutput(reason),
	})
	if buildErr != nil {
		return errors.Join(err, buildErr)
	}
	return failure
}

func inputFailure(cause error) error {
	return tool.FailureFromCause(tool.FailureKindFailed, cause)
}
