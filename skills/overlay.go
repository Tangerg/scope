package skills

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"github.com/samber/lo"
)

// Overlay combines sources. The first source that has a skill provides all of
// it, even if the skill is invalid there or lacks a resource. Nil sources are
// ignored.
func Overlay(sources ...ResourceSource) *OverlaySource {
	kept := make([]ResourceSource, 0, len(sources))
	for _, s := range sources {
		if !lo.IsNil(s) {
			kept = append(kept, s)
		}
	}
	return &OverlaySource{sources: kept}
}

// OverlaySource is the source that [Overlay] returns. The zero value has no
// skills.
type OverlaySource struct {
	sources []ResourceSource
}

var _ Source = (*OverlaySource)(nil)
var _ ResourceSource = (*OverlaySource)(nil)

// List fails if a skill that one source lists is invalid in an earlier source.
func (o *OverlaySource) List(ctx context.Context) ([]Summary, error) {
	listed, err := o.listFirstSeen(ctx)
	if err != nil {
		return nil, err
	}
	names := slices.Sorted(maps.Keys(listed))
	var out []Summary
	for _, name := range names {
		summary, err := o.ownedSummary(ctx, listed[name])
		if err != nil {
			return nil, err
		}
		out = append(out, summary)
	}
	return out, nil
}

type listedSummary struct {
	summary     Summary
	sourceIndex int
}

func (o *OverlaySource) listFirstSeen(ctx context.Context) (map[string]listedSummary, error) {
	if err := contextError(ctx, "list"); err != nil {
		return nil, err
	}
	listed := make(map[string]listedSummary)
	for sourceIndex, src := range o.sources {
		if err := contextError(ctx, "list"); err != nil {
			return nil, err
		}
		summaries, err := src.List(ctx)
		if ctxErr := contextError(ctx, "list"); ctxErr != nil {
			return nil, errors.Join(err, ctxErr)
		}
		if err != nil {
			return nil, err
		}
		for _, summary := range summaries {
			if err := summary.Validate(); err != nil {
				return nil, fmt.Errorf("%w summary %q: %w", ErrInvalidSkill, summary.Name, err)
			}
			if _, dup := listed[summary.Name]; !dup {
				listed[summary.Name] = listedSummary{summary: summary, sourceIndex: sourceIndex}
			}
		}
	}
	return listed, nil
}

func (o *OverlaySource) ownedSummary(ctx context.Context, listed listedSummary) (Summary, error) {
	if err := contextError(ctx, "list"); err != nil {
		return Summary{}, err
	}
	if listed.sourceIndex == 0 {
		return listed.summary, nil
	}
	higher := OverlaySource{sources: o.sources[:listed.sourceIndex]}
	owned, err := higher.Lookup(ctx, listed.summary.Name)
	if ctxErr := contextError(ctx, "list"); ctxErr != nil {
		return Summary{}, errors.Join(err, ctxErr)
	}
	switch {
	case err == nil:
		return owned, nil
	case missingSkill(err):
		return listed.summary, nil
	default:
		return Summary{}, fmt.Errorf("skills: list: %w", err)
	}
}

func (o *OverlaySource) Lookup(ctx context.Context, name string) (Summary, error) {
	if err := ValidateName(name); err != nil {
		return Summary{}, err
	}
	operation := fmt.Sprintf("lookup %q", name)
	return o.resolve(ctx, name, operation, func(src ResourceSource) (Summary, error) {
		summary, err := src.Lookup(ctx, name)
		if ctxErr := contextError(ctx, operation); ctxErr != nil {
			return Summary{}, errors.Join(err, ctxErr)
		}
		if err != nil {
			return Summary{}, err
		}
		if err := summary.Validate(); err != nil {
			return Summary{}, invalidSkill(name, err)
		}
		if summary.Name != name {
			return Summary{}, invalidSkill(name, ErrNameMismatch)
		}
		return summary, nil
	})
}

func (o *OverlaySource) Load(ctx context.Context, name string) (*Skill, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	operation := fmt.Sprintf("load %q", name)
	return o.resolve(ctx, name, operation, func(src ResourceSource) (*Skill, error) {
		skill, err := src.Load(ctx, name)
		if ctxErr := contextError(ctx, operation); ctxErr != nil {
			return nil, errors.Join(err, ctxErr)
		}
		if err != nil {
			return nil, err
		}
		if err := skill.ValidateFor(name); err != nil {
			return nil, err
		}
		return skill, nil
	})
}

func (o *OverlaySource) OpenResource(ctx context.Context, name, resource string) (fs.File, error) {
	if err := ValidateResourceRequest(name, resource); err != nil {
		return nil, err
	}
	operation := fmt.Sprintf("open resource %q/%q", name, resource)
	return o.resolve(ctx, name, operation, func(src ResourceSource) (fs.File, error) {
		file, err := src.OpenResource(ctx, name, resource)
		return receivedResourceFile(ctx, operation, name, resource, file, err)
	})
}

func (o *OverlaySource) resolve[T any](ctx context.Context, name, operation string, lookup func(ResourceSource) (T, error)) (T, error) {
	var zero T
	if err := contextError(ctx, operation); err != nil {
		return zero, err
	}
	var errs []error
	for _, src := range o.sources {
		if err := contextError(ctx, operation); err != nil {
			return zero, err
		}
		value, err := lookup(src)
		if err == nil {
			return value, nil
		}
		if !missingSkill(err) {
			return zero, err
		}
		errs = append(errs, err)
	}
	if len(errs) == 0 {
		return zero, fmt.Errorf("skills: skill %q: %w", name, ErrSkillNotFound)
	}
	return zero, errors.Join(errs...)
}
