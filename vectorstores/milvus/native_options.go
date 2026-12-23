package milvus

import (
	"github.com/milvus-io/milvus-proto/go-api/v3/commonpb"
	"github.com/milvus-io/milvus-proto/go-api/v3/milvuspb"
	"github.com/milvus-io/milvus-proto/go-api/v3/schemapb"
	"github.com/milvus-io/milvus/client/v3/entity"
	"github.com/milvus-io/milvus/client/v3/milvusclient"
)

const (
	identitiesParam = "ids"
	cursorParam     = "after"
	identityFilter  = fieldID + " in {" + identitiesParam + "}"
	cursorFilter    = fieldID + " > {" + cursorParam + "}"
	// The SDK does not export this key of its iterator.
	reduceStopForBestKey = "reduce_stop_for_best"
)

// The iterator of the SDK puts a VARCHAR cursor into its expression without
// escaping it.
type sourcePage struct {
	collection string
	after      string
}

func (s sourcePage) Request() (*milvuspb.QueryRequest, error) {
	options := milvusclient.NewQueryOption(s.collection).WithLimit(sourcePageSize).
		WithOutputFields(membershipFields...).WithConsistencyLevel(entity.ClStrong)
	if s.after != "" {
		options.WithFilter(cursorFilter).WithTemplateParam(cursorParam, s.after)
	}
	request, err := options.Request()
	if err != nil {
		return nil, err
	}
	request.QueryParams = append(request.QueryParams, &commonpb.KeyValuePair{Key: milvusclient.IteratorKey, Value: "true"}, &commonpb.KeyValuePair{Key: reduceStopForBestKey, Value: "true"})
	return request, nil
}

type nativeDeletion struct {
	collection string
	ids        []string
}

func (n nativeDeletion) Request() (*milvuspb.DeleteRequest, error) {
	request, err := milvusclient.NewDeleteOption(n.collection).WithExpr(identityFilter).Request()
	if err != nil {
		return nil, err
	}
	request.ConsistencyLevel = commonpb.ConsistencyLevel_Strong
	request.ExprTemplateValues = map[string]*schemapb.TemplateValue{
		identitiesParam: {Val: &schemapb.TemplateValue_ArrayVal{ArrayVal: &schemapb.TemplateArrayValue{Data: &schemapb.TemplateArrayValue_StringData{StringData: &schemapb.StringArray{Data: n.ids}}}}},
	}
	return request, nil
}
