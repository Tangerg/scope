package skills

import (
	"errors"
	"fmt"
	"io/fs"
)

var (
	ErrInvalidSkill = errors.New("skills: invalid skill")
	// ErrSkillNotFound reports an absent skill. It is an [fs.ErrNotExist],
	// which alone reports an absent resource of an existing skill.
	ErrSkillNotFound      = fmt.Errorf("skills: skill not found: %w", fs.ErrNotExist)
	ErrNilSkill           = errors.New("skills: skill must not be nil")
	ErrNilFilesystem      = errors.New("skills: filesystem must not be nil")
	ErrNilSource          = errors.New("skills: source must not be nil")
	ErrNilResourceFile    = errors.New("skills: resource source returned a nil file without an error")
	ErrResourceNotRegular = errors.New("skills: resource must be a regular file")
	ErrInvalidLimit       = errors.New("skills: invalid limit")
	ErrContentTooLarge    = errors.New("skills: content exceeds configured limit")
	ErrRepositoryLarge    = errors.New("skills: repository exceeds configured entry limit")

	ErrNoFrontmatter = errors.New("skills: SKILL.md must open with a YAML frontmatter block delimited by ---")

	ErrNameEmpty    = errors.New("skills: name must not be empty")
	ErrNameTooLong  = fmt.Errorf("skills: name exceeds %d characters", maxNameLen)
	ErrNameInvalid  = errors.New("skills: name must be lowercase alphanumerics joined by single hyphens (no leading, trailing, or consecutive hyphens)")
	ErrNameMismatch = errors.New("skills: frontmatter name must match the skill directory name")

	ErrDescriptionEmpty   = errors.New("skills: description must not be empty")
	ErrDescriptionTooLong = fmt.Errorf("skills: description exceeds %d characters", maxDescriptionLen)

	ErrCompatibilityTooLong = fmt.Errorf("skills: compatibility exceeds %d characters", maxCompatibilityLen)

	ErrResourcePath = errors.New("skills: resource path escapes the skill directory")
)

// operationError joins errs and names the operation that failed. It returns nil
// if every error is nil.
func operationError(operation string, errs ...error) error {
	if err := errors.Join(errs...); err != nil {
		return fmt.Errorf("skills: %s: %w", operation, err)
	}
	return nil
}

func invalidSkill(name string, cause error) error {
	return fmt.Errorf("%w %q: %w", ErrInvalidSkill, name, cause)
}

func missingSkill(err error) bool {
	return errors.Is(err, ErrSkillNotFound) && onlyMissing(err)
}

func onlyMissing(err error) bool {
	if !errors.Is(err, fs.ErrNotExist) && !errors.Is(err, ErrSkillNotFound) {
		return false
	}
	for err != nil {
		var joined interface{ Unwrap() []error }
		if !errors.As(err, &joined) {
			break
		}
		causes := joined.Unwrap()
		if len(causes) == 1 {
			err = causes[0]
			continue
		}
		for _, cause := range causes {
			if !onlyMissing(cause) {
				return false
			}
		}
		break
	}
	return true
}
