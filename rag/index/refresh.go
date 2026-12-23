package index

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

type RefreshConfig struct {
	// Source is the revision that Documents come from. It is required even if
	// there are none.
	Source *document.Provenance
	// Documents holds all documents of the revision. An empty slice removes the
	// source from the index, and nil is an error.
	Documents []*document.Document
	// ProcessingRevision names the version of the code that made Documents.
	// When it changes, all of them are embedded again.
	ProcessingRevision string
	// Previous is the receipt of the last refresh of this source, or nil for
	// the first one.
	Previous *RevisionReceipt
}

// RevisionReceipt records what a [Refresh] stored. The caller keeps one for
// each source and destination, for the next [RefreshConfig]. Documents maps the
// ID of each document to a digest of the whole document.
type RevisionReceipt struct {
	Source             string              `json:"source"`
	Revision           string              `json:"revision"`
	ProcessingRevision string              `json:"processing_revision"`
	Space              vectorstore.SpaceID `json:"space"`
	Documents          map[string]string   `json:"documents"`
	Digest             string              `json:"digest,omitzero"`
}

func (r RevisionReceipt) clone() RevisionReceipt {
	r.Documents = maps.Clone(r.Documents)
	return r
}

func (r RevisionReceipt) digest() (string, error) {
	r.Digest = ""
	return contentDigest(r)
}

func contentDigest(value any) (string, error) {
	wire, err := jsonv2.Marshal(value)
	if err != nil {
		return "", err
	}
	canonical := jsontext.Value(wire)
	if err := canonical.Format(jsontext.ReorderRawObjects(true)); err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

// Refresh is a prepared change of an index. After an error Apply can be
// repeated without embedding the documents again.
type Refresh struct {
	destination vectorstore.Upserter
	deleter     vectorstore.IDDeleter
	removed     []string
	receipt     RevisionReceipt
	batch       *vectorstore.Batch
}

func (r Refresh) Apply(ctx context.Context) (RevisionReceipt, error) {
	if err := ctx.Err(); err != nil {
		return RevisionReceipt{}, err
	}
	if r.destination == nil {
		return RevisionReceipt{}, errors.New("rag/index: unprepared source refresh")
	}
	if r.batch != nil {
		if err := r.destination.Upsert(ctx, r.batch.Clone()); err != nil {
			return RevisionReceipt{}, err
		}
	}
	if r.deleter != nil {
		if err := r.deleter.DeleteIDs(ctx, slices.Clone(r.removed)); err != nil {
			return RevisionReceipt{}, err
		}
	}
	return r.receipt.clone(), nil
}

func refreshReceipt(space vectorstore.SpaceID, config RefreshConfig) (RevisionReceipt, error) {
	if strings.TrimSpace(config.ProcessingRevision) == "" {
		return RevisionReceipt{}, errors.New("rag/index: refresh requires a processing revision")
	}
	if err := config.Source.RequireRevision(); err != nil {
		return RevisionReceipt{}, err
	}
	if config.Documents == nil {
		return RevisionReceipt{}, errors.New("rag/index: refresh requires an explicit document snapshot")
	}
	if len(config.Documents) > 0 {
		if err := vectorstore.ValidateDocuments(config.Documents); err != nil {
			return RevisionReceipt{}, err
		}
	}
	receipt := RevisionReceipt{
		Source: config.Source.Source, Revision: config.Source.Revision, ProcessingRevision: config.ProcessingRevision,
		Space: space, Documents: make(map[string]string, len(config.Documents)),
	}
	for _, doc := range config.Documents {
		if doc.Provenance == nil || doc.Provenance.Source != receipt.Source || doc.Provenance.Revision != receipt.Revision {
			return RevisionReceipt{}, errors.New("rag/index: refresh accepts one complete source revision")
		}
		digest, err := contentDigest(doc)
		if err != nil {
			return RevisionReceipt{}, err
		}
		receipt.Documents[doc.ID] = digest
	}
	var err error
	receipt.Digest, err = receipt.digest()
	return receipt, err
}
