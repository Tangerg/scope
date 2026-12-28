// Package index embeds documents and writes them to a vector store.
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
	ragvector "github.com/Tangerg/scope/rag/vector"
)

// Destination is a vector store for a [Writer].
type Destination interface {
	vectorstore.Upserter
	Space() vectorstore.SpaceID
	// CheckDocument returns an error if the store cannot hold the document,
	// which it must not change. The [Writer] calls it before it embeds
	// anything, with a document that [vectorstore.ValidateDocument] accepts.
	CheckDocument(*document.Document) error
}

type WriterConfig struct {
	Destination Destination
	Encoder     *ragvector.Encoder
	Formatter   document.Formatter
	Batching    BatchConfig
}

type Writer struct{ config WriterConfig }

func NewWriter(config WriterConfig) (*Writer, error) {
	if lo.IsNil(config.Destination) || config.Encoder == nil {
		return nil, errors.New("rag/index: destination and encoder are required")
	}
	if err := config.Encoder.Space().Require(config.Destination.Space()); err != nil {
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

// Prepare embeds documents, each of which must have a source revision, and
// returns the batch for the destination. A caller that stores the batch itself
// can retry without embedding the documents again.
func (w *Writer) Prepare(ctx context.Context, documents []*document.Document) (*vectorstore.Batch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := vectorstore.ValidateDocuments(documents); err != nil {
		return nil, err
	}
	docs := make([]*document.Document, len(documents))
	for i, doc := range documents {
		if err := doc.Provenance.RequireRevision(); err != nil {
			return nil, fmt.Errorf("rag/index: document %d: %w", i, err)
		}
		if err := w.config.Destination.CheckDocument(doc); err != nil {
			return nil, fmt.Errorf("rag/index: document %d: %w", i, err)
		}
		docs[i] = doc.Clone()
	}
	var err error
	texts := make([]string, len(docs))
	for i, doc := range docs {
		if cancelErr := ctx.Err(); cancelErr != nil {
			return nil, cancelErr
		}
		texts[i] = doc.Text
		if w.config.Formatter != nil {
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

// PrepareRefresh prepares the change from the previous revision of a source to
// the one in config, and embeds the documents that are new or changed.
//
// The sources of one destination must have different document IDs, and the next
// refresh of a source must wait until Apply has succeeded. Apply stores the new
// records before it deletes the old ones, so a search in between can return
// both.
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
