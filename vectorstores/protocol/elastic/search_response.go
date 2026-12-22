package elastic

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

const (
	exactTotalRelation = "eq"
	routingField       = "_routing"
)

type SearchResponse struct {
	ScrollID        string        `json:"_scroll_id"`
	TerminatedEarly *bool         `json:"terminated_early"`
	TimedOut        *bool         `json:"timed_out"`
	Shards          *SearchShards `json:"_shards"`
	Hits            *SearchHits   `json:"hits"`
}

func (s SearchResponse) Validate(index string) error {
	if s.TerminatedEarly != nil && *s.TerminatedEarly || s.TimedOut == nil || *s.TimedOut || s.Shards == nil || s.Shards.Total == nil || s.Shards.Successful == nil || s.Shards.Failed == nil || *s.Shards.Total <= 0 || *s.Shards.Failed != 0 || *s.Shards.Successful != *s.Shards.Total {
		return errors.New("elastic: native search is incomplete or lacks shard acknowledgments")
	}
	if s.Hits == nil || s.Hits.Hits == nil || s.Hits.Total == nil || s.Hits.Total.Value == nil || *s.Hits.Total.Value < 0 || s.Hits.Total.Relation != exactTotalRelation {
		return errors.New("elastic: native search lacks complete hits or an exact total")
	}
	for _, hit := range *s.Hits.Hits {
		if hit.Index != index {
			return errors.New("elastic: native hit is outside the concrete index")
		}
	}
	return nil
}

type SearchShards struct {
	Total      *int `json:"total"`
	Successful *int `json:"successful"`
	Failed     *int `json:"failed"`
}

type SearchHits struct {
	Total *SearchTotal `json:"total"`
	Hits  *[]Hit       `json:"hits"`
}

type SearchTotal struct {
	Value    *int64 `json:"value"`
	Relation string `json:"relation"`
}

type Hit struct {
	Index       string                       `json:"_index"`
	ID          string                       `json:"_id"`
	Routing     string                       `json:"_routing"`
	Fields      map[string][]json.RawMessage `json:"fields"`
	SeqNo       *int64                       `json:"_seq_no"`
	PrimaryTerm *int64                       `json:"_primary_term"`
	Score       *float64                     `json:"_score"`
	Source      json.RawMessage              `json:"_source"`
}

func (h Hit) validate() error {
	if h.Index == "" || h.Routing != "" || len(h.Fields[routingField]) != 0 {
		return errors.New("elastic: native hit has no concrete index or uses custom routing")
	}
	if len(h.Source) == 0 {
		return errors.New("elastic: native hit is missing stored _source")
	}
	return vectorstore.ValidateDocumentID(h.ID)
}

// document decodes a ranked record; its search result admits it.
func (h Hit) document() (*document.Document, error) {
	if err := h.validate(); err != nil {
		return nil, err
	}
	var record struct {
		Content      string `json:"content"`
		MetadataJSON string `json:"metadata_json"`
	}
	if err := jsonv2.Unmarshal(h.Source, &record, jsonv2.RejectUnknownMembers(true)); err != nil {
		return nil, err
	}
	doc := &document.Document{ID: h.ID, Text: record.Content}
	return doc, doc.UnmarshalStoredMetadata([]byte(record.MetadataJSON))
}

// version is the write a record was read at; a conditional delete holds the
// record to it.
type version struct {
	seqNo       int64
	primaryTerm int64
}

func (h Hit) version() (version, error) {
	if h.SeqNo == nil || h.PrimaryTerm == nil || *h.SeqNo < 0 || *h.PrimaryTerm <= 0 {
		return version{}, errors.New("elastic: native hit is missing valid concurrency tokens")
	}
	return version{seqNo: *h.SeqNo, primaryTerm: *h.PrimaryTerm}, nil
}
