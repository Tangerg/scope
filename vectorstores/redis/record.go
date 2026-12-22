package redis

import (
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	goredis "github.com/redis/go-redis/v9"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/metadata"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/keyword"
)

// nativeMetric is the Redis vector distance metric parsed from FT.INFO; score
// selects its formula from it, so the accepted set and the scoring branches must
// name the same values.
type nativeMetric string

const (
	metricCosine nativeMetric = "COSINE"
	metricL2     nativeMetric = "L2"
	metricIP     nativeMetric = "IP"
)

type nativeSchema struct {
	indexedTerms bool
	prefix       string
	dimensions   int
	metric       nativeMetric
}

func (n nativeMetric) valid() bool {
	return n == metricCosine || n == metricL2 || n == metricIP
}

// readAttributes admits exactly the fields this store writes: an optional
// terms TAG, the content TEXT, and one FLOAT32 embedding, which sets the
// dimension and metric.
func (n *nativeSchema) readAttributes(attributes []goredis.FTAttribute) error {
	vectorFound := false
	for _, attribute := range attributes {
		if attribute.Identifier != attribute.Attribute {
			return fmt.Errorf("%w: native aliases are unsupported", ErrIncompatibleIndex)
		}
		switch {
		case attribute.Attribute == termsField && attribute.Type == goredis.SearchFieldTypeTag.String():
			n.indexedTerms = true
		case attribute.Attribute == contentField && attribute.Type == goredis.SearchFieldTypeText.String():
		case vectorFound || attribute.Attribute != embeddingField || attribute.Type != goredis.SearchFieldTypeVector.String() || attribute.DataType != vectorElementTypeFloat32 || attribute.Dim <= 0:
			return fmt.Errorf("%w: requires one FLOAT32 embedding field", ErrIncompatibleIndex)
		case !nativeMetric(attribute.DistanceMetric).valid():
			return fmt.Errorf("%w: unsupported distance %q", ErrIncompatibleIndex, attribute.DistanceMetric)
		default:
			n.dimensions, n.metric, vectorFound = attribute.Dim, nativeMetric(attribute.DistanceMetric), true
		}
	}
	if !vectorFound {
		return fmt.Errorf("%w: embedding field is missing", ErrIncompatibleIndex)
	}
	return nil
}

func (n nativeSchema) vector(values []float64) ([]byte, error) {
	narrowed, err := vectorstore.Narrow(values, n.dimensions)
	if err == nil && n.metric == metricCosine {
		err = vectorstore.RequireDirection(narrowed)
	}
	if err != nil {
		return nil, err
	}
	return float32sToBytes(narrowed), nil
}

func (n nativeSchema) decodeHit(hit goredis.Document) (*document.Document, vectorstore.Score, error) {
	id, ok := strings.CutPrefix(hit.ID, n.prefix)
	if !ok {
		return nil, 0, fmt.Errorf("redis: native key %q is outside the document namespace", hit.ID)
	}
	distance, err := strconv.ParseFloat(hit.Fields[distanceFieldName], 64)
	if err != nil {
		return nil, 0, fmt.Errorf("redis: distance of %q: %w", id, err)
	}
	doc := &document.Document{ID: id, Text: hit.Fields[contentField]}
	if err = doc.UnmarshalStoredMetadata([]byte(hit.Fields[metadataField])); err != nil {
		return nil, 0, fmt.Errorf("redis: decode metadata of %q: %w", id, err)
	}
	return doc, n.score(distance), nil
}

// score maps a native distance totally; Core rejects the invalid ones it
// yields. Construction admits only the three metrics, so cosine is the other case.
func (n nativeSchema) score(distance float64) vectorstore.Score {
	switch n.metric {
	case metricL2:
		return vectorstore.ScoreFromDistance(distance)
	case metricIP:
		return vectorstore.ScoreFromOneMinusInnerProductDistance(distance)
	default:
		return vectorstore.ScoreFromCosineDistance(distance)
	}
}

type hashRecord struct {
	key, content, metadata, terms string
	vector                        []byte
}

// Hex confines each term to lowercase ASCII independent of TAG case handling
// and escaping. The comma separates whole tokens and cannot occur in a token.
func tagValues(m metadata.Map) (string, error) {
	terms, err := keyword.Project(m)
	if err != nil {
		return "", err
	}
	for i, t := range terms {
		terms[i] = hex.EncodeToString([]byte(t))
	}
	return strings.Join(terms, termsSeparator), nil
}
