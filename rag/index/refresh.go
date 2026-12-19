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
	// Source identifies the complete revision, even when it has no documents.
	Source *document.Provenance
	// A non-nil empty snapshot removes the previous documents for this source.
	Documents          []*document.Document
	ProcessingRevision string
	Previous           *RevisionReceipt
}

// RevisionReceipt identifies an acknowledged source snapshot. It is scoped to
// one destination, which the Host also associates with the receipt. Documents
// maps each ID to its content digest, including metadata and provenance.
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
	// Digest the complete object, including fields written directly by streaming encoders.
	canonical := jsontext.Value(wire)
	if err := canonical.Format(jsontext.ReorderRawObjects(true)); err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}

// Refresh retains the destination that admitted the frozen batch. Apply can
// be retried after acknowledgment loss without calling the encoder again.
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
