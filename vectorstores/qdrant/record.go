package qdrant

import (
	"errors"
	"fmt"
	"math"

	qdrantclient "github.com/qdrant/go-client/qdrant"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/keyword"
)

type nativeSchema struct {
	dimensions int
	metric     qdrantclient.Distance
}

func (n *nativeSchema) read(info *qdrantclient.CollectionInfo) error {
	params := info.GetConfig().GetParams()
	vector := params.GetVectorsConfig().GetParams()
	if vector == nil || vector.Size == 0 || vector.Size > math.MaxInt || vector.MultivectorConfig != nil || len(params.GetSparseVectorsConfig().GetMap()) != 0 || params.GetShardingMethod() == qdrantclient.ShardingMethod_Custom {
		return fmt.Errorf("%w: requires one unnamed dense vector with automatic sharding", ErrIncompatibleCollection)
	}
	if kind := vector.GetDatatype(); kind != qdrantclient.Datatype_Default && kind != qdrantclient.Datatype_Float32 {
		return fmt.Errorf("%w: requires native FLOAT32 storage", ErrIncompatibleCollection)
	}
	switch vector.Distance {
	case qdrantclient.Distance_Cosine, qdrantclient.Distance_Dot, qdrantclient.Distance_Euclid, qdrantclient.Distance_Manhattan:
	default:
		return fmt.Errorf("%w: unsupported native metric", ErrIncompatibleCollection)
	}
	n.dimensions, n.metric = int(vector.Size), vector.Distance
	return nil
}

// score maps a native score totally; Core rejects the invalid ones it yields.
// Construction admits only the four metrics, so cosine is the remaining case.
func (n nativeSchema) score(raw float64) vectorstore.Score {
	switch n.metric {
	case qdrantclient.Distance_Dot:
		return vectorstore.ScoreFromInnerProduct(raw)
	case qdrantclient.Distance_Euclid, qdrantclient.Distance_Manhattan:
		return vectorstore.ScoreFromDistance(raw)
	default:
		return vectorstore.ScoreFromCosineSimilarity(raw)
	}
}

func decodePoint(id *qdrantclient.PointId, payload map[string]*qdrantclient.Value) (*document.Document, error) {
	identity, err := formatPointID(id)
	if err != nil {
		return nil, err
	}
	content, contentOK := payload[contentField].GetKind().(*qdrantclient.Value_StringValue)
	facts, factsOK := payload[metadataField].GetKind().(*qdrantclient.Value_StringValue)
	if !contentOK || !factsOK {
		return nil, errors.New("qdrant: content and metadata_json must be strings")
	}
	doc := &document.Document{ID: identity, Text: content.StringValue}
	if err = doc.UnmarshalStoredMetadata([]byte(facts.StringValue)); err != nil {
		return nil, err
	}
	return doc, nil
}

func encodeRecord(doc *document.Document) (*qdrantclient.PointStruct, error) {
	id, err := parsePointID(doc.ID)
	if err != nil {
		return nil, err
	}
	facts, err := doc.MarshalStoredMetadata()
	if err != nil {
		return nil, err
	}
	terms, err := keyword.Project(doc.Metadata)
	if err != nil {
		return nil, err
	}
	list := &qdrantclient.ListValue{}
	for _, t := range terms {
		list.Values = append(list.Values, qdrantclient.NewValueString(t))
	}
	return &qdrantclient.PointStruct{Id: id, Payload: map[string]*qdrantclient.Value{
		termsField:    {Kind: &qdrantclient.Value_ListValue{ListValue: list}},
		contentField:  {Kind: &qdrantclient.Value_StringValue{StringValue: doc.Text}},
		metadataField: {Kind: &qdrantclient.Value_StringValue{StringValue: string(facts)}},
	}}, nil
}
