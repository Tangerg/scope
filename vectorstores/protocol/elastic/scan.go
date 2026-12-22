package elastic

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
)

const (
	scrollPath           = "/_search/scroll"
	scrollKeepAlive      = "1m"
	scrollCleanupTimeout = 5 * time.Second
	// scrollPageSize bounds the records of one page, within the result window.
	scrollPageSize = 1000
)

type scanRequest struct {
	searchMembers
	Version bool     `json:"seq_no_primary_term"`
	Sort    []string `json:"sort"`
}

// selectMatches reads the metadata of every record in one scroll and returns
// the version of each match by its ID.
func (s *Store) selectMatches(meter *vectorstore.ScanMeter, predicate filter.Predicate) (selected map[string]version, err error) {
	size := min(scrollPageSize, s.index.resultWindow)
	body, err := jsonv2.Marshal(scanRequest{
		searchMembers: newSearchMembers(size, MetadataField),
		Version:       true,
		Sort:          []string{"_doc"},
	})
	if err != nil {
		return nil, err
	}
	cursor := scrollCursor{client: s.client}
	defer func() {
		if err = errors.Join(err, cursor.close(meter.Context())); err != nil {
			selected = nil
		}
	}()
	next := call{
		method:      http.MethodPost,
		path:        s.config.index().path(searchEndpoint),
		query:       url.Values{"scroll": {scrollKeepAlive}, "allow_partial_search_results": {"false"}},
		contentType: mediaTypeJSON,
		body:        body,
	}
	selected = make(map[string]version)
	for seen, total := 0, -1; seen != total; {
		raw, callErr := s.client.readPage(meter, next)
		page, decodeErr := cursor.decodePage(raw)
		if err = errors.Join(callErr, decodeErr); err != nil {
			return nil, err
		}
		if err = page.Validate(s.config.IndexName); err != nil {
			return nil, err
		}
		if total < 0 {
			// The declared total is charged before any record is decoded.
			total = int(*page.Hits.Total.Value)
			if err = meter.ChargePage(total, 0); err != nil {
				return nil, err
			}
		}
		hits := *page.Hits.Hits
		seen += len(hits)
		if len(hits) == 0 && seen != total || seen > total {
			return nil, errors.New("elastic: scroll does not hold its declared total")
		}
		for _, hit := range hits {
			held, matched, admitErr := hit.matches(predicate)
			if admitErr != nil {
				return nil, admitErr
			}
			if matched {
				selected[hit.ID] = held
			}
		}
		if next, err = cursor.next(); err != nil {
			return nil, err
		}
	}
	return selected, nil
}

// matches reports whether a scanned record satisfies the predicate, with the
// version it was read at.
func (h Hit) matches(predicate filter.Predicate) (version, bool, error) {
	if err := h.validate(); err != nil {
		return version{}, false, err
	}
	var record struct {
		MetadataJSON string `json:"metadata_json"`
	}
	if err := jsonv2.Unmarshal(h.Source, &record, jsonv2.RejectUnknownMembers(true)); err != nil {
		return version{}, false, err
	}
	var doc document.Document
	if err := doc.UnmarshalStoredMetadata([]byte(record.MetadataJSON)); err != nil {
		return version{}, false, err
	}
	held, err := h.version()
	if err != nil {
		return version{}, false, err
	}
	matched, err := filter.Match(predicate, doc.Metadata)
	return held, matched, err
}

// A damaged page can still allocate a server cursor. Its latest complete ID
// must outlive page admission and caller cancellation so cleanup can release it.
type scrollCursor struct {
	client *client
	id     string
}

func (s *scrollCursor) decodePage(raw []byte) (SearchResponse, error) {
	var page SearchResponse
	err := jsonv2.Unmarshal(raw, &page)
	if page.ScrollID != "" {
		s.id = page.ScrollID
	}
	return page, err
}

func (s *scrollCursor) next() (call, error) {
	body, err := jsonv2.Marshal(struct {
		ID       string `json:"scroll_id"`
		Lifetime string `json:"scroll"`
	}{ID: s.id, Lifetime: scrollKeepAlive})
	return call{method: http.MethodPost, path: scrollPath, contentType: mediaTypeJSON, body: body}, err
}

func (s *scrollCursor) close(ctx context.Context) error {
	if s.id == "" {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), scrollCleanupTimeout)
	defer cancel()
	body, err := jsonv2.Marshal(struct {
		IDs []string `json:"scroll_id"`
	}{IDs: []string{s.id}})
	if err != nil {
		return err
	}
	raw, err := s.client.read(cleanup, call{method: http.MethodDelete, path: scrollPath, contentType: mediaTypeJSON, body: body})
	if err != nil {
		return err
	}
	var outcome struct {
		Succeeded *bool `json:"succeeded"`
		Freed     *int  `json:"num_freed"`
	}
	if err := jsonv2.Unmarshal(raw, &outcome); err != nil {
		return err
	}
	if outcome.Succeeded == nil || !*outcome.Succeeded || outcome.Freed == nil || *outcome.Freed < 0 {
		return errors.New("elastic: native scroll cleanup was not acknowledged")
	}
	return nil
}
