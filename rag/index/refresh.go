package index

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"strings"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

type RefreshConfig struct {
	Documents          []*document.Document
	ProcessingRevision string
	Previous           *RevisionReceipt
}

// RevisionReceipt identifies an acknowledged source snapshot. It is scoped to
// one destination, which the Host also associates with the receipt.
type RevisionReceipt struct {
	Source             string              `json:"source"`
	Revision           string              `json:"revision"`
	ProcessingRevision string              `json:"processing_revision"`
	Space              vectorstore.SpaceID `json:"space"`
	Documents          []string            `json:"documents"`
	Digest             string              `json:"digest"`
}

func (r RevisionReceipt) clone() RevisionReceipt {
	r.Documents = slices.Clone(r.Documents)
	return r
}

func (r RevisionReceipt) succeeds(prior RevisionReceipt) error {
	if r.Source != prior.Source || r.Space != prior.Space || !slices.Equal(r.Documents, prior.Documents) || prior.Digest == "" {
		return errors.New("rag/index: refresh requires the same source, space and document identities")
	}
	return nil
}

// Refresh retains the destination that admitted the frozen batch. Apply can
// be retried after acknowledgment loss without calling the encoder again.
type Refresh struct {
	destination vectorstore.Upserter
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
	return r.receipt.clone(), nil
}

func refreshReceipt(space vectorstore.SpaceID, config RefreshConfig) (RevisionReceipt, error) {
	if strings.TrimSpace(config.ProcessingRevision) == "" {
		return RevisionReceipt{}, errors.New("rag/index: refresh requires a processing revision")
	}
	if err := vectorstore.ValidateDocuments(config.Documents); err != nil {
		return RevisionReceipt{}, err
	}
	docs := slices.Clone(config.Documents)
	slices.SortFunc(docs, func(a, b *document.Document) int { return cmp.Compare(a.ID, b.ID) })
	receipt := RevisionReceipt{ProcessingRevision: config.ProcessingRevision, Space: space, Documents: make([]string, len(docs))}
	for index, doc := range docs {
		if err := doc.Provenance.RequireRevision(); err != nil {
			return RevisionReceipt{}, err
		}
		if index == 0 {
			receipt.Source, receipt.Revision = doc.Provenance.Source, doc.Provenance.Revision
		} else if doc.Provenance.Source != receipt.Source || doc.Provenance.Revision != receipt.Revision {
			return RevisionReceipt{}, errors.New("rag/index: refresh accepts one complete source revision")
		}
		receipt.Documents[index] = doc.ID
	}
	wire, err := jsonv2.Marshal(struct {
		Revision RevisionReceipt
		Docs     []*document.Document
	}{receipt, docs}, jsonv2.Deterministic(true))
	if err != nil {
		return RevisionReceipt{}, err
	}
	sum := sha256.Sum256(wire)
	receipt.Digest = hex.EncodeToString(sum[:])
	return receipt, nil
}
