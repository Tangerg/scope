package skills

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	maxNameLen          = 64
	maxDescriptionLen   = 1024
	maxCompatibilityLen = 500
)

// Frontmatter is the YAML block at the start of a SKILL.md.
type Frontmatter struct {
	// Name satisfies [ValidateName] and equals the name of the skill's
	// directory.
	Name          string            `yaml:"name"`
	Description   string            `yaml:"description"`
	License       string            `yaml:"license,omitempty"`
	Compatibility string            `yaml:"compatibility,omitempty"`
	Metadata      map[string]string `yaml:"metadata,omitempty"`
	// AllowedTools is a space-separated list of pre-approved tools, which this
	// package does not enforce.
	AllowedTools string `yaml:"allowed-tools,omitempty"`
}

func (f Frontmatter) AllowedToolNames() []string {
	return strings.Fields(f.AllowedTools)
}

func (f Frontmatter) Validate() error {
	var errs []error

	if err := ValidateName(f.Name); err != nil {
		errs = append(errs, err)
	}
	for _, field := range []struct{ name, value string }{
		{"description", f.Description},
		{"license", f.License},
		{"compatibility", f.Compatibility},
		{"allowed-tools", f.AllowedTools},
	} {
		if !utf8.ValidString(field.value) {
			errs = append(errs, fmt.Errorf("%w: %s must be valid UTF-8", ErrInvalidSkill, field.name))
		}
	}
	for key, value := range f.Metadata {
		if !utf8.ValidString(key) || !utf8.ValidString(value) {
			errs = append(errs, fmt.Errorf("%w: metadata keys and values must be valid UTF-8", ErrInvalidSkill))
		}
	}

	// The specification measures these limits in characters, not bytes.
	descriptionLen := utf8.RuneCountInString(f.Description)
	switch {
	case strings.TrimSpace(f.Description) == "":
		errs = append(errs, ErrDescriptionEmpty)
	case descriptionLen > maxDescriptionLen:
		errs = append(errs, fmt.Errorf("%w: %d characters", ErrDescriptionTooLong, descriptionLen))
	}

	if compatibilityLen := utf8.RuneCountInString(f.Compatibility); compatibilityLen > maxCompatibilityLen {
		errs = append(errs, fmt.Errorf("%w: %d characters", ErrCompatibilityTooLong, compatibilityLen))
	}

	return errors.Join(errs...)
}

// ValidateName returns an error unless name consists of lowercase letters and
// numbers joined by single hyphens, is in Unicode NFKC form, and is within the
// length limit of the specification.
func ValidateName(name string) error {
	if strings.TrimSpace(name) == "" {
		return ErrNameEmpty
	}
	if !utf8.ValidString(name) || strings.TrimSpace(name) != name || !norm.NFKC.IsNormalString(name) {
		return fmt.Errorf("%w: %q", ErrNameInvalid, name)
	}
	switch {
	case utf8.RuneCountInString(name) > maxNameLen:
		return fmt.Errorf("%w: %d characters", ErrNameTooLong, utf8.RuneCountInString(name))
	case name != strings.ToLower(name), strings.HasPrefix(name, "-"), strings.HasSuffix(name, "-"), strings.Contains(name, "--"):
		return fmt.Errorf("%w: %q", ErrNameInvalid, name)
	}
	for _, character := range name {
		if character != '-' && !unicode.IsLetter(character) && !unicode.IsNumber(character) {
			return fmt.Errorf("%w: %q", ErrNameInvalid, name)
		}
	}
	return nil
}
