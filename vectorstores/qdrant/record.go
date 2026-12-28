package qdrant

import (
	"errors"
	"fmt"
	"math"

	sdkqdrant "github.com/qdrant/go-client/qdrant"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/keyword"
)

type nativeSchema struct {
	dimensions int
	metric     sdkqdrant.Distance
}

func (n *nativeSchema) read(info *sdkqdrant.CollectionInfo) error {
	params := info.GetConfig().GetParams()
	vector := params.GetVectorsConfig().GetParams()
	if vector == nil || vector.Size == 0 || vector.Size > math.MaxInt || vector.MultivectorConfig != nil || len(params.GetSparseVectorsConfig().GetMap()) != 0 || params.GetShardingMethod() == sdkqdrant.ShardingMethod_Custom {
		return fmt.Errorf("%w: requires one unnamed dense vector with automatic sharding", ErrIncompatibleCollection)
	}
	if kind := vector.GetDatatype(); kind != sdkqdrant.Datatype_Default && kind != sdkqdrant.Datatype_Float32 {
		return fmt.Errorf("%w: requires native FLOAT32 storage", ErrIncompatibleCollection)
	}
	switch vector.Distance {
	case sdkqdrant.Distance_Cosine, sdkqdrant.Distance_Dot, sdkqdrant.Distance_Euclid, sdkqdrant.Distance_Manhattan:
	default:
		return fmt.Errorf("%w: unsupported native metric", ErrIncompatibleCollection)
	}
	n.dimensions, n.metric = int(vector.Size), vector.Distance
	return nil
}

func (n nativeSchema) score(raw float64) vectorstore.Score {
	switch n.metric {
	case sdkqdrant.Distance_Dot:
		return vectorstore.ScoreFromInnerProduct(raw)
	case sdkqdrant.Distance_Euclid, sdkqdrant.Distance_Manhattan:
		return vectorstore.ScoreFromDistance(raw)
	default:
		return vectorstore.ScoreFromCosineSimilarity(raw)
	}
}

func decodePoint(id *sdkqdrant.PointId, payload map[string]*sdkqdrant.Value) (*document.Document, error) {
	identity, err := formatPointID(id)
	if err != nil {
		return nil, err
	}
	content, contentOK := payload[contentField].GetKind().(*sdkqdrant.Value_StringValue)
	facts, factsOK := payload[metadataField].GetKind().(*sdkqdrant.Value_StringValue)
	if !contentOK || !factsOK {
		return nil, errors.New("qdrant: content and metadata_json must be strings")
	}
	doc := &document.Document{ID: identity, Text: content.StringValue}
	if err = doc.UnmarshalStoredMetadata([]byte(facts.StringValue)); err != nil {
		return nil, err
	}
	return doc, nil
}

func encodeRecord(doc *document.Document) (*sdkqdrant.PointStruct, error) {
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
	list := &sdkqdrant.ListValue{}
	for _, t := range terms {
		list.Values = append(list.Values, sdkqdrant.NewValueString(t))
	}
	return &sdkqdrant.PointStruct{Id: id, Payload: map[string]*sdkqdrant.Value{
		termsField:    {Kind: &sdkqdrant.Value_ListValue{ListValue: list}},
		contentField:  {Kind: &sdkqdrant.Value_StringValue{StringValue: doc.Text}},
		metadataField: {Kind: &sdkqdrant.Value_StringValue{StringValue: string(facts)}},
	}}, nil
}
