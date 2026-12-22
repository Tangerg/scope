package elastic

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/httpguard"
)

const (
	bulkPath = "/_bulk"
	// Small delete actions otherwise amplify a bounded request into an unbounded receipt.
	bulkPublicationActionLimit = 512
)

type operation string

const (
	operationIndex  operation = "index"
	operationDelete operation = "delete"
)

// bulkPlan admits every complete action before publication, so a late oversized
// record cannot leave an earlier mutation prefix applied. The caller supplies
// each ID once.
type bulkPlan struct {
	index     indexName
	maxBytes  int
	operation operation
	// absenceCompletes reports that a missing document completes the action: an
	// unconditional delete has nothing left to remove, while a conditional one
	// requires the exact version it selected.
	absenceCompletes bool
	publications     []*bulkPublication
}

type bulkPublication struct {
	body bytes.Buffer
	ids  []string
}

type bulkTarget struct {
	Index       indexName `json:"_index"`
	ID          string    `json:"_id"`
	SeqNo       *int64    `json:"if_seq_no,omitzero"`
	PrimaryTerm *int64    `json:"if_primary_term,omitzero"`
}

// add encodes one action, with the record an index action writes, onto the
// publication being filled. A complete action that does not fit opens the next.
func (b *bulkPlan) add(id string, held *version, record *StoredDocument) error {
	if err := requireNativeID(id); err != nil {
		return err
	}
	target := bulkTarget{Index: b.index, ID: id}
	if held != nil {
		target.SeqNo, target.PrimaryTerm = &held.seqNo, &held.primaryTerm
	}
	if len(b.publications) == 0 {
		b.publications = append(b.publications, new(bulkPublication))
	}
	publication := b.publications[len(b.publications)-1]
	start := publication.body.Len()
	encoder := jsontext.NewEncoder(&publication.body)
	if err := jsonv2.MarshalEncode(encoder, map[operation]bulkTarget{b.operation: target}); err != nil {
		return err
	}
	if record != nil {
		if err := jsonv2.MarshalEncode(encoder, record); err != nil {
			return err
		}
	}
	size := publication.body.Len() - start
	if size > b.maxBytes {
		return fmt.Errorf("elastic: encoded action for %q requires %d bytes; MaxBulkBytes is %d", id, size, b.maxBytes)
	}
	if len(publication.ids) == bulkPublicationActionLimit || publication.body.Len() > b.maxBytes {
		next := new(bulkPublication)
		next.body.Write(publication.body.Bytes()[start:])
		publication.body.Truncate(start)
		b.publications = append(b.publications, next)
		publication = next
	}
	publication.ids = append(publication.ids, id)
	return nil
}

func (b *bulkPlan) publish(ctx context.Context, client *client) error {
	for i, publication := range b.publications {
		if err := b.send(ctx, client, publication); err != nil {
			if b.operation != operationIndex {
				return err
			}
			outcome, cause := vectorstore.WriteOutcome{Unconfirmed: publication.ids}, err
			if w, ok := errors.AsType[*vectorstore.WriteError](err); ok {
				outcome, cause = w.Outcome(), w.Unwrap()
			}
			for _, prior := range b.publications[:i] {
				outcome.Acknowledged = append(outcome.Acknowledged, prior.ids...)
			}
			for _, later := range b.publications[i+1:] {
				outcome.Unattempted = append(outcome.Unattempted, later.ids...)
			}
			return vectorstore.NewWriteError(cause, outcome)
		}
	}
	return nil
}

func (b *bulkPlan) send(ctx context.Context, client *client, publication *bulkPublication) error {
	raw, readErr := client.read(ctx, call{method: http.MethodPost, path: bulkPath, contentType: mediaTypeNDJSON, body: publication.body.Bytes()})
	if _, invalidStatus := errors.AsType[*httpguard.ResponseError](readErr); invalidStatus {
		return readErr
	}
	var response bulkResponse
	decodeErr := jsonv2.Unmarshal(raw, &response)
	cause := errors.Join(readErr, decodeErr)
	if decodeErr != nil && !errors.Is(decodeErr, io.ErrUnexpectedEOF) {
		return cause
	}
	cause = errors.Join(cause, response.validate(b, publication.ids))
	if cause == nil || b.operation != operationIndex {
		return cause
	}
	return response.writeFailure(b.index, publication.ids, cause)
}
