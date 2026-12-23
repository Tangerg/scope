package pinecone

import (
	"errors"
	"fmt"
	"strings"
	"unicode"

	pineconesdk "github.com/pinecone-io/go-pinecone/v8/pinecone"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/httpguard"
	"github.com/Tangerg/scope/vectorstores/protocol/keyword"
)

// Pinecone limits the metadata of a record to 40 KB and does not say how it
// counts them.
const metadataByteBudget = 40_000

// The limit of Pinecone for the ID of a record and the name of a namespace.
const maxNativeIdentifierBytes = 512

type nativeSchema struct {
	dimensions int
	metric     pineconesdk.IndexMetric
}

func servingServerless(index *pineconesdk.Index, name string) bool {
	if index == nil || index.Name != name || index.Host == "" || index.Schema == nil || index.Status == nil || !index.Status.Ready {
		return false
	}
	deployment := index.Deployment
	return deployment != nil && deployment.Managed != nil && deployment.Pod == nil && deployment.Byoc == nil
}

// Pinecone returns the host without its scheme, which is HTTPS. The SDK also
// uses the host as a gRPC target, which cannot have a path.
func validIndexHost(host string) bool {
	if !strings.Contains(host, schemeSeparator) {
		host = httpsScheme + schemeSeparator + host
	}
	_, err := httpguard.ParseOrigin(host)
	return err == nil && !strings.HasSuffix(host, "/")
}

const (
	httpsScheme     = "https"
	schemeSeparator = "://"
)

const maxIndexDimension = 20000

func (n *nativeSchema) read(index *pineconesdk.Index, name string) error {
	if !servingServerless(index, name) {
		return fmt.Errorf("%w: requires a ready dense serverless native index with declared dimensions and host", ErrIncompatibleIndex)
	}
	vector := index.Schema.Fields[vectorField].DenseVector
	if vector == nil || vector.Dimension <= 0 || vector.Dimension > maxIndexDimension {
		return fmt.Errorf("%w: requires a dense %s field with valid dimensions", ErrIncompatibleIndex, vectorField)
	}
	if !validIndexHost(index.Host) {
		return fmt.Errorf("%w: native index has an invalid host", ErrIncompatibleIndex)
	}
	switch vector.Metric {
	case pineconesdk.IndexMetricCosine, pineconesdk.IndexMetricDotproduct, pineconesdk.IndexMetricEuclidean:
	default:
		return fmt.Errorf("%w: unsupported native metric %q", ErrIncompatibleIndex, vector.Metric)
	}
	n.dimensions = int(vector.Dimension)
	n.metric = vector.Metric
	return nil
}

func (n nativeSchema) score(raw float64) vectorstore.Score {
	switch n.metric {
	case pineconesdk.IndexMetricDotproduct:
		return vectorstore.ScoreFromInnerProduct(raw)
	case pineconesdk.IndexMetricEuclidean:
		return vectorstore.ScoreFromDistance(raw)
	default:
		return vectorstore.ScoreFromCosineSimilarity(raw)
	}
}

func decodePoint(point *pineconesdk.Vector) (*document.Document, error) {
	if point == nil || point.Metadata == nil {
		return nil, errors.New("pinecone: native record lacks its metadata")
	}
	text, textOK := point.Metadata.Fields[contentField].GetKind().(*structpb.Value_StringValue)
	facts, factsOK := point.Metadata.Fields[metadataField].GetKind().(*structpb.Value_StringValue)
	if !textOK || !factsOK {
		return nil, errors.New("pinecone: native content and metadata_json must be strings")
	}
	doc := &document.Document{ID: point.Id, Text: text.StringValue}
	if err := doc.UnmarshalStoredMetadata([]byte(facts.StringValue)); err != nil {
		return nil, err
	}
	return doc, nil
}

func encodeRecord(doc *document.Document) (*pineconesdk.Vector, error) {
	if err := validateNativeIdentifier(doc.ID, false); err != nil {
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
	list := &structpb.ListValue{}
	for _, t := range terms {
		list.Values = append(list.Values, structpb.NewStringValue(t))
	}
	point := &pineconesdk.Vector{Id: doc.ID, Metadata: &structpb.Struct{Fields: map[string]*structpb.Value{termsField: structpb.NewListValue(list), contentField: structpb.NewStringValue(doc.Text), metadataField: structpb.NewStringValue(string(facts))}}}
	if size := proto.Size(point.Metadata); size > metadataByteBudget {
		return nil, fmt.Errorf("%w: pinecone document %q metadata requires %d protobuf bytes; admission budget is %d", vectorstore.ErrInvalidDocument, doc.ID, size, metadataByteBudget)
	}
	return point, nil
}

func validateNativeIdentifier(value string, allowEmpty bool) error {
	if value == "" && !allowEmpty {
		return vectorstore.ErrMissingDocumentID
	}
	if len(value) > maxNativeIdentifierBytes {
		return fmt.Errorf("pinecone: native identifier exceeds %d ASCII characters", maxNativeIdentifierBytes)
	}
	for i := range len(value) {
		if value[i] == 0 || value[i] > unicode.MaxASCII {
			return errors.New("pinecone: native identifier must be ASCII without NUL")
		}
	}
	return nil
}

// The operator $in also matches a list that contains one of its values.
func nativeFilter(predicate filter.Predicate) (*pineconesdk.MetadataFilter, error) {
	if predicate.IsZero() {
		return nil, nil
	}
	term, err := keyword.EqualString(predicate)
	if err != nil {
		return nil, err
	}
	items := []*structpb.Value{structpb.NewStringValue(term)}
	return &structpb.Struct{Fields: map[string]*structpb.Value{termsField: structpb.NewStructValue(&structpb.Struct{Fields: map[string]*structpb.Value{"$in": structpb.NewListValue(&structpb.ListValue{Values: items})}})}}, nil
}
