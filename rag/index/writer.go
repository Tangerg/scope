// Package index prepares and embeds source-bound documents before sending precomputed records
// to a native index. The encoder and database need not share a transaction.
package index

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/embedding"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/rag/vector"
)

// Destination checks provider-specific input constraints before model I/O. Upsert
// must still validate the current collection and the returned coordinates.
type Destination interface {
	vectorstore.Upserter
	CheckDocuments(context.Context, vectorstore.SpaceID, []*document.Document) error
}

type WriterConfig struct {
	Destination Destination
	Encoder     *vector.Encoder
	Formatter   document.Formatter
	Batching    BatchConfig
}

type Writer struct{ config WriterConfig }

func NewWriter(config WriterConfig) (*Writer, error) {
	if lo.IsNil(config.Destination) || config.Encoder == nil {
		return nil, errors.New("rag/index: destination and encoder are required")
	}
	if err := config.Encoder.Space().Validate(); err != nil {
		return nil, err
	}
	if config.Formatter != nil && lo.IsNil(config.Formatter) {
		return nil, errors.New("rag/index: nil formatter")
	}
	if err := config.Batching.validate(); err != nil {
		return nil, err
	}
	return &Writer{config: config}, nil
}

func (w *Writer) Write(ctx context.Context, documents []*document.Document) error {
	batch, err := w.Prepare(ctx, documents)
	if err != nil {
		return err
	}
	return w.config.Destination.Upsert(ctx, batch)
}

// Prepare freezes the exact embeddings and records before a write. A caller
// recovering from a missing index acknowledgment can resubmit this batch.
func (w *Writer) Prepare(ctx context.Context, documents []*document.Document) (*vectorstore.Batch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := vectorstore.ValidateDocuments(documents); err != nil {
		return nil, err
	}
	docs := make([]*document.Document, len(documents))
	for i, doc := range documents {
		if sourceErr := doc.Provenance.RequireRevision(); sourceErr != nil {
			return nil, fmt.Errorf("rag/index: document %d: %w", i, sourceErr)
		}
		docs[i] = doc.Clone()
	}
	// Admission inspects a projection; it does not own the records subsequently encoded.
	admission := make([]*document.Document, len(docs))
	for i, doc := range docs {
		admission[i] = doc.Clone()
	}
	if err := w.config.Destination.CheckDocuments(ctx, w.config.Encoder.Space(), admission); err != nil {
		return nil, err
	}
	var err error
	texts := make([]string, len(docs))
	for i, doc := range docs {
		if cancelErr := ctx.Err(); cancelErr != nil {
			return nil, cancelErr
		}
		texts[i] = doc.Text
		if w.config.Formatter != nil {
			// A formatter owns its working copy, never the record whose identity
			// and source have already passed destination admission.
			texts[i], err = w.config.Formatter.Format(doc.Clone())
			if err != nil {
				return nil, fmt.Errorf("rag/index: format document %d: %w", i, err)
			}
		}
	}
	if inputErr := (&embedding.Request{Texts: texts}).Validate(); inputErr != nil {
		return nil, fmt.Errorf("rag/index: formatted embedding input: %w", inputErr)
	}
	groups, err := w.config.Batching.batches(ctx, texts)
	if err != nil {
		return nil, err
	}
	batch := &vectorstore.Batch{Space: w.config.Encoder.Space(), Records: make([]vectorstore.Record, len(docs))}
	offset := 0
	for _, group := range groups {
		values, err := w.config.Encoder.EncodeDocuments(ctx, group)
		if err != nil {
			return nil, err
		}
		for j, coords := range values {
			batch.Records[offset+j] = vectorstore.Record{Document: docs[offset+j], Values: coords}
		}
		offset += len(group)
	}
	if err := batch.ValidateFor(batch.Space); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return batch, nil
}

// PrepareRefresh admits a complete source revision. The Host binds each receipt
// to its destination, gives sources disjoint document IDs there, and serializes
// refreshes until Apply is acknowledged. New records are written before obsolete
// IDs are removed. Readers can observe both sets during that transition.
func (w *Writer) PrepareRefresh(ctx context.Context, config RefreshConfig) (Refresh, error) {
	if err := ctx.Err(); err != nil {
		return Refresh{}, err
	}
	receipt, err := refreshReceipt(w.config.Encoder.Space(), config)
	if err != nil {
		return Refresh{}, err
	}
	plan := Refresh{destination: w.config.Destination, receipt: receipt}
	changed := config.Documents
	if prior := config.Previous; prior != nil {
		digest, digestErr := prior.digest()
		if digestErr != nil {
			return Refresh{}, digestErr
		}
		if digest != prior.Digest || receipt.Source != prior.Source || receipt.Space != prior.Space {
			return Refresh{}, errors.New("rag/index: previous receipt does not identify an intact snapshot for this source and space")
		}
		for id := range prior.Documents {
			if _, present := receipt.Documents[id]; !present {
				plan.removed = append(plan.removed, id)
			}
		}
		if len(plan.removed) > 0 {
			deleter, ok := w.config.Destination.(vectorstore.IDDeleter)
			if !ok {
				return Refresh{}, errors.New("rag/index: removing obsolete documents requires a destination with ID deletion")
			}
			slices.Sort(plan.removed)
			plan.deleter = deleter
		}
		if receipt.ProcessingRevision == prior.ProcessingRevision {
			changed = make([]*document.Document, 0, len(config.Documents))
			for _, doc := range config.Documents {
				if prior.Documents[doc.ID] != receipt.Documents[doc.ID] {
					changed = append(changed, doc)
				}
			}
		}
	}
	if len(changed) > 0 {
		plan.batch, err = w.Prepare(ctx, changed)
		if err != nil {
			return Refresh{}, err
		}
	}
	if err := ctx.Err(); err != nil {
		return Refresh{}, err
	}
	return plan, nil
}
