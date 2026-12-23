package skills

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"

	"github.com/samber/lo"
)

// Reference identifies the exact content of the resource at Path, or, if Path
// is empty, of the skill's instructions without the frontmatter. It grants no
// access.
type Reference struct {
	Name   string `json:"name"`
	Path   string `json:"path,omitzero"`
	Digest string `json:"digest"`
}

var ErrUnresolvedReference = errors.New("skills: exact content unavailable")

// NewReference returns the Reference of data, which must be the complete
// content.
func NewReference(name, path string, data []byte) (Reference, error) {
	if err := validateTarget(name, path); err != nil {
		return Reference{}, err
	}
	h := sha256.New()
	for _, field := range []string{name, path} {
		_, _ = h.Write(binary.BigEndian.AppendUint64(nil, uint64(len(field))))
		_, _ = h.Write([]byte(field))
	}
	_, _ = h.Write(data)
	return Reference{Name: name, Path: path, Digest: hex.EncodeToString(h.Sum(nil))}, nil
}

func validateTarget(name, path string) error {
	if path != "" {
		return ValidateResourceRequest(name, path)
	}
	return ValidateName(name)
}

type ContentSource interface {
	ResourceOpener
	Load(context.Context, string) (*Skill, error)
}

// Resolve reads the content from source again and returns it if it still
// matches. Missing or different content is an [ErrUnresolvedReference].
// maxResourceBytes limits a resource but not the instructions.
func (r Reference) Resolve(ctx context.Context, source ContentSource, maxResourceBytes int64) ([]byte, error) {
	if err := validateTarget(r.Name, r.Path); err != nil {
		return nil, err
	}
	raw, err := hex.DecodeString(r.Digest)
	if err != nil || len(raw) != sha256.Size {
		return nil, ErrUnresolvedReference
	}
	if lo.IsNil(source) {
		return nil, ErrNilSource
	}
	var data []byte
	if r.Path == "" {
		const operation = "resolve instructions"
		if ctxErr := contextError(ctx, operation); ctxErr != nil {
			return nil, ctxErr
		}
		var s *Skill
		s, err = source.Load(ctx, r.Name)
		if ctxErr := contextError(ctx, operation); ctxErr != nil {
			return nil, errors.Join(err, ctxErr)
		}
		if err == nil {
			if err = s.ValidateFor(r.Name); err != nil {
				return nil, err
			}
			data = []byte(s.Instructions)
		}
	} else {
		var truncated bool
		data, truncated, err = ReadResource(ctx, source, r.Name, r.Path, maxResourceBytes)
		if err == nil && truncated {
			return nil, ErrContentTooLarge
		}
	}
	if err != nil {
		if onlyMissing(err) {
			return nil, errors.Join(ErrUnresolvedReference, err)
		}
		return nil, err
	}
	got, err := NewReference(r.Name, r.Path, data)
	if err != nil {
		return nil, err
	}
	if got != r {
		return nil, ErrUnresolvedReference
	}
	return data, nil
}
