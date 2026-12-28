package skills

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
)

const (
	frontmatterFence           = "---"
	frontmatterReadBufferBytes = 4096
)

// Skill is the content of a SKILL.md.
type Skill struct {
	Frontmatter
	Instructions string
}

// Parse parses a SKILL.md. The instructions are everything after the
// frontmatter, unchanged.
func Parse(content []byte) (*Skill, error) {
	skill, err := parse(content)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidSkill, err)
	}
	return skill, nil
}

func parse(content []byte) (*Skill, error) {
	metadata, consumed, err := readFrontmatter(context.Background(), bytes.NewReader(content), int64(len(content)))
	if err != nil {
		return nil, err
	}
	return parseSkill(metadata, content[consumed:])
}

func parseSkill(header, body []byte) (*Skill, error) {
	var metadata Frontmatter
	if err := yaml.Unmarshal(header, &metadata); err != nil {
		return nil, fmt.Errorf("parse frontmatter: %w", err)
	}

	skill := &Skill{
		Frontmatter:  metadata,
		Instructions: string(body),
	}
	if err := skill.Validate(); err != nil {
		return nil, err
	}
	return skill, nil
}

func readFrontmatter(ctx context.Context, reader io.Reader, maxBytes int64) ([]byte, int64, error) {
	limited := io.LimitReader(contextReader{ctx: ctx, reader: reader}, maxBytes+1)
	input := &frontmatterReader{reader: limited}
	buffered := bufio.NewReaderSize(input, int(min(maxBytes+1, frontmatterReadBufferBytes)))

	var metadata bytes.Buffer
	var bytesRead int64
	for lineNumber := 0; ; lineNumber++ {
		text, readErr := buffered.ReadString('\n')
		if contextErr := contextCause(ctx); contextErr != nil {
			return nil, 0, errors.Join(readErr, input.failure, contextErr)
		}
		if input.failure != nil {
			return nil, 0, input.failure
		}
		bytesRead += int64(len(text))
		if bytesRead > maxBytes {
			return nil, 0, fmt.Errorf("%w: frontmatter exceeds %d bytes", ErrContentTooLarge, maxBytes)
		}
		line := strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
		if lineNumber == 0 {
			if strings.TrimPrefix(line, "\ufeff") != frontmatterFence {
				return nil, 0, ErrNoFrontmatter
			}
		} else if line == frontmatterFence {
			return metadata.Bytes(), bytesRead, nil
		} else {
			metadata.WriteString(text)
		}
		if readErr != nil {
			return nil, 0, ErrNoFrontmatter
		}
	}
}

type frontmatterReader struct {
	reader  io.Reader
	failure error
}

func (f *frontmatterReader) Read(buffer []byte) (int, error) {
	count, err := f.reader.Read(buffer)
	if err != nil && err != io.EOF { //nolint:errorlint // A joined EOF can include an I/O failure; only the bare sentinel is clean completion.
		f.failure = err
	}
	return count, err
}

func (s *Skill) Validate() error {
	if s == nil {
		return ErrNilSkill
	}
	if !utf8.ValidString(s.Instructions) {
		return fmt.Errorf("%w: instructions must be valid UTF-8", ErrInvalidSkill)
	}
	return s.Frontmatter.Validate()
}

// ValidateFor returns an error unless s is valid and its name is name.
func (s *Skill) ValidateFor(name string) error {
	if err := s.Validate(); err != nil {
		return invalidSkill(name, err)
	}
	if err := s.matchDirectoryName(name); err != nil {
		return invalidSkill(name, err)
	}
	return nil
}

func (s *Skill) matchDirectoryName(name string) error {
	if s.Name != name {
		return fmt.Errorf("%w: frontmatter %q vs directory %q", ErrNameMismatch, s.Name, name)
	}
	return nil
}

// Summary is what [Source.List] tells about a skill.
type Summary struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

func (s Summary) Validate() error {
	return (Frontmatter{Name: s.Name, Description: s.Description}).Validate()
}

func (s Skill) Summary() Summary {
	return Summary{Name: s.Name, Description: s.Description}
}
