package mongodb

import (
	"errors"
	"fmt"
	"math"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/vectorstores/protocol/keyword"
)

type nativeSimilarity string

const (
	simCosine     nativeSimilarity = "cosine"
	simEuclidean  nativeSimilarity = "euclidean"
	simDotProduct nativeSimilarity = "dotProduct"
)

// Unit vectors can lose exact unit length when their coordinates become FLOAT32.
// One FLOAT32 ULP at one admits that rounding without normalizing host input.
const unitMagnitudeTolerance = 1.0 / (1 << 23)

type nativeSchema struct {
	dimensions   int
	similarity   nativeSimilarity
	vectorPath   string
	indexedTerms bool
}

func (n *nativeSchema) read(raw bson.Raw, name string, space vectorstore.SpaceID) error {
	const (
		indexTypeVectorSearch = "vectorSearch"
		indexStatusReady      = "READY"
		indexFieldFilter      = "filter"
		indexFieldVector      = "vector"
	)
	var index struct {
		Name       string `bson:"name"`
		Type       string `bson:"type"`
		Status     string `bson:"status"`
		Queryable  bool   `bson:"queryable"`
		Definition struct {
			Fields []struct {
				Type       string           `bson:"type"`
				Path       string           `bson:"path"`
				Dimensions int              `bson:"numDimensions"`
				Similarity nativeSimilarity `bson:"similarity"`
			} `bson:"fields"`
		} `bson:"latestDefinition"`
	}
	if err := bson.Unmarshal(raw, &index); err != nil {
		return err
	}
	if index.Name != name || index.Type != indexTypeVectorSearch || index.Status != indexStatusReady || !index.Queryable {
		return errors.New("mongodb: requires the named READY vectorSearch index")
	}
	vectors, identity := 0, false
	for _, field := range index.Definition.Fields {
		switch field.Type {
		case indexFieldFilter:
			if field.Path == termsField {
				n.indexedTerms = true
			}
			if field.Path == idField {
				identity = true
			}
		case indexFieldVector:
			if field.Path != space.StorageKey() {
				return vectorstore.ErrIncompatibleSpace
			}
			n.vectorPath = field.Path
			n.similarity = field.Similarity
			if field.Dimensions <= 0 {
				return errors.New("mongodb: requires one embedding vector with a native dimension")
			}
			switch field.Similarity {
			case simCosine, simEuclidean, simDotProduct:
			default:
				return errors.New("mongodb: unsupported native vector similarity")
			}
			vectors++
			n.dimensions = field.Dimensions
		default:
			return errors.New("mongodb: unsupported native vector index field")
		}
	}
	if vectors != 1 || !identity {
		return errors.New("mongodb: requires one embedding vector and an _id filter path")
	}
	return nil
}

// scoped restricts a native filter to this store's namespace: a document
// belongs to it only when it carries the store's vector path.
func (n nativeSchema) scoped(where bson.M) bson.M {
	where[n.vectorPath] = bson.M{"$exists": true}
	return where
}

// vector admits the coordinates the index can compare; it never normalizes them.
func (n nativeSchema) vector(values []float64) ([]float32, error) {
	narrowed, err := vectorstore.Narrow(values, n.dimensions)
	if err != nil {
		return nil, err
	}
	switch n.similarity {
	case simCosine:
		err = vectorstore.RequireDirection(narrowed)
	case simDotProduct:
		err = requireUnitLength(narrowed)
	}
	return narrowed, err
}

func requireUnitLength(values []float32) error {
	var squared float64
	for _, value := range values {
		squared += float64(value) * float64(value)
	}
	if math.Abs(math.Sqrt(squared)-1) > unitMagnitudeTolerance {
		return fmt.Errorf("%w: mongodb dotProduct requires a unit FLOAT32 vector", vectorstore.ErrInvalidRequest)
	}
	return nil
}

func encodeRecord(doc *document.Document) (bson.M, error) {
	facts, err := doc.MarshalStoredMetadata()
	if err != nil {
		return nil, err
	}
	terms, err := keyword.Project(doc.Metadata)
	if err != nil {
		return nil, err
	}
	return bson.M{idField: doc.ID, contentField: doc.Text, metadataField: string(facts), termsField: terms}, nil
}

// storedRecord is one record as read. A scan reads no content, and only a
// search has a score.
type storedRecord struct {
	ID       string   `bson:"_id"`
	Metadata string   `bson:"metadata_json"`
	Content  string   `bson:"content"`
	Score    *float64 `bson:"score"`
}

func (s storedRecord) document() (*document.Document, error) {
	doc := &document.Document{ID: s.ID, Text: s.Content}
	if err := doc.UnmarshalStoredMetadata([]byte(s.Metadata)); err != nil {
		return nil, fmt.Errorf("mongodb: decode metadata of %q: %w", s.ID, err)
	}
	return doc, nil
}
