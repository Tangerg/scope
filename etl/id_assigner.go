package etl

import (
	"errors"
	"fmt"
	"strings"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
)

type IDAssignerConfig struct {
	Generator IDGenerator

	// Overwrite replaces existing IDs.
	Overwrite bool
}

// IDAssigner gives IDs to copies of documents.
type IDAssigner struct {
	generator IDGenerator
	overwrite bool
}

func NewIDAssigner(config IDAssignerConfig) (*IDAssigner, error) {
	if lo.IsNil(config.Generator) {
		return nil, errors.New("etl: ID generator is required")
	}
	return &IDAssigner{
		generator: config.Generator,
		overwrite: config.Overwrite,
	}, nil
}

// Assign returns a copy of each document with an ID. If one fails, it returns
// none.
func (i *IDAssigner) Assign(docs []*document.Document) ([]*document.Document, error) {
	owned := make([]*document.Document, len(docs))
	for index, doc := range docs {
		if doc == nil {
			return nil, fmt.Errorf("etl: assign ID to document %d: %w", index, ErrNilDocument)
		}
		if err := doc.Validate(); err != nil {
			return nil, fmt.Errorf("etl: assign ID to document %d: %w", index, err)
		}
		owned[index] = doc.Clone()
	}

	for index, doc := range owned {
		if i.overwrite {
			doc.ID = ""
		} else if doc.ID != "" {
			continue
		}
		if err := i.assignDocument(doc); err != nil {
			return nil, fmt.Errorf("etl: assign ID to document %d: %w", index, err)
		}
	}
	return owned, nil
}

func (i *IDAssigner) assignDocument(doc *document.Document) error {
	generated, err := i.generator.Generate(doc.Clone())
	if err != nil {
		return err
	}
	if generated == "" || generated != strings.TrimSpace(generated) {
		return errors.New("etl: ID generator returned a blank or padded ID")
	}
	candidate := *doc
	candidate.ID = generated
	if err := candidate.Validate(); err != nil {
		return fmt.Errorf("etl: ID generator produced an invalid document: %w", err)
	}
	doc.ID = candidate.ID
	return nil
}
