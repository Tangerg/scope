package weaviate

import (
	"encoding/binary"
	"errors"
	"math"

	"github.com/google/uuid"
	pb "github.com/weaviate/weaviate/grpc/generated/protocol/v1"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
)

// Weaviate takes the coordinates of a vector as little-endian float32 values.
func packVector(values []float32) *pb.Vectors {
	b := make([]byte, 0, len(values)*4)
	for _, v := range values {
		b = binary.LittleEndian.AppendUint32(b, math.Float32bits(v))
	}
	return &pb.Vectors{Name: vectorName, Type: pb.Vectors_VECTOR_TYPE_SINGLE_FP32, VectorBytes: b}
}

func searchRequest(collection string, request *vectorstore.Query, values []float32, where *pb.Filters, alpha *float32) *pb.SearchRequest {
	named := packVector(values)
	targets := &pb.Targets{TargetVectors: []string{vectorName}}
	near := &pb.NearVector{Targets: targets, VectorForTargets: []*pb.VectorForTarget{{Name: vectorName, Vectors: []*pb.Vectors{named}}}}
	meta := &pb.MetadataRequest{Uuid: true}
	out := &pb.SearchRequest{
		Collection: collection,
		Limit:      uint32(request.Options.ResultLimit()),
		Metadata:   meta,
		Properties: &pb.PropertiesRequest{NonRefProperties: []string{fieldContent, fieldMetadata}},
		Filters:    where,
	}
	if request.Options.Mode == vectorstore.SearchModeHybrid {
		meta.Score = true
		out.HybridSearch = &pb.Hybrid{
			Query:         request.LexicalText,
			Properties:    []string{fieldContent},
			FusionType:    pb.Hybrid_FUSION_TYPE_RELATIVE_SCORE,
			AlphaParam:    alpha,
			UseAlphaParam: true,
			Targets:       targets,
			NearVector:    near,
		}
	} else {
		meta.Distance = true
		out.NearVector = near
	}
	return out
}

func decodeHit(hit *pb.SearchResult, mode vectorstore.SearchMode) (*document.Document, float64, error) {
	m := hit.GetMetadata()
	id, err := uuid.FromBytes(m.GetIdAsBytes())
	if err != nil || id == uuid.Nil {
		return nil, 0, ErrInvalidObjectID
	}
	fields := hit.GetProperties().GetNonRefProps().GetFields()
	text, okText := fields[fieldContent].GetKind().(*pb.Value_TextValue)
	facts, okFacts := fields[fieldMetadata].GetKind().(*pb.Value_TextValue)
	if !okText || !okFacts {
		return nil, 0, errors.New("weaviate: content and metadata must be text")
	}
	doc := &document.Document{ID: id.String(), Text: text.TextValue}
	if err := doc.UnmarshalStoredMetadata([]byte(facts.TextValue)); err != nil {
		return nil, 0, err
	}
	if mode == vectorstore.SearchModeHybrid {
		if !m.ScorePresent {
			return nil, 0, errors.New("weaviate: missing hybrid score")
		}
		return doc, float64(m.Score), nil
	}
	if !m.DistancePresent {
		return nil, 0, errors.New("weaviate: missing native distance")
	}
	return doc, float64(m.Distance), nil
}
