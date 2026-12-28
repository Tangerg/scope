package pinecone

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	sdkpinecone "github.com/pinecone-io/go-pinecone/v8/pinecone"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/Tangerg/scope/core/vectorstore"
)

func declaredIndex() *sdkpinecone.Index {
	return &sdkpinecone.Index{Tags: new(sdkpinecone.IndexTags{SpaceTag: string(fixtureSpace)}), Name: "documents", Host: "native.fixture", Schema: &sdkpinecone.IndexSchema{Fields: map[string]sdkpinecone.IndexSchemaField{vectorField: {DenseVector: &sdkpinecone.DenseVectorField{Dimension: 2, Metric: sdkpinecone.IndexMetricCosine}}}}, Status: &sdkpinecone.IndexStatus{Ready: true}, Deployment: &sdkpinecone.IndexDeployment{Managed: &sdkpinecone.ManagedDeployment{Cloud: sdkpinecone.CloudAWS, Region: "us-east-1"}}}
}

func TestNativePolicyHasNoConfiguredCompetitorOrDefault(t *testing.T) {
	for _, metric := range []sdkpinecone.IndexMetric{sdkpinecone.IndexMetricCosine, sdkpinecone.IndexMetricDotproduct, sdkpinecone.IndexMetricEuclidean} {
		index := declaredIndex()
		index.Schema.Fields[vectorField].DenseVector.Metric = metric
		var schema nativeSchema
		if err := schema.read(index, index.Name); err != nil || schema.dimensions != 2 || schema.metric != metric {
			t.Fatalf("schema=%v error=%v", schema, err)
		}
		index.Host = "https://native.fixture"
		if err := schema.read(index, index.Name); err != nil {
			t.Fatal(err)
		}
	}
	for name, mutate := range map[string]func(*sdkpinecone.Index){
		"wrong name":          func(index *sdkpinecone.Index) { index.Name = "other" },
		"missing host":        func(index *sdkpinecone.Index) { index.Host = "" },
		"invalid host":        func(index *sdkpinecone.Index) { index.Host = "http://:1234" },
		"empty query":         func(index *sdkpinecone.Index) { index.Host = "https://native.fixture?" },
		"empty fragment":      func(index *sdkpinecone.Index) { index.Host = "https://native.fixture#" },
		"credentials":         func(index *sdkpinecone.Index) { index.Host = "https://user@native.fixture" },
		"host path":           func(index *sdkpinecone.Index) { index.Host = "native.fixture/path" },
		"host query":          func(index *sdkpinecone.Index) { index.Host = "https://native.fixture?scope=a" },
		"non-HTTP host":       func(index *sdkpinecone.Index) { index.Host = "ftp://native.fixture" },
		"missing schema":      func(index *sdkpinecone.Index) { index.Schema = nil },
		"zero dimension":      func(index *sdkpinecone.Index) { index.Schema.Fields[vectorField].DenseVector.Dimension = 0 },
		"too many dimensions": func(index *sdkpinecone.Index) { index.Schema.Fields[vectorField].DenseVector.Dimension = 20001 },
		"unknown metric":      func(index *sdkpinecone.Index) { index.Schema.Fields[vectorField].DenseVector.Metric = "unknown" },
		"missing vector":      func(index *sdkpinecone.Index) { delete(index.Schema.Fields, vectorField) },
		"sparse type": func(index *sdkpinecone.Index) {
			index.Schema.Fields[vectorField] = sdkpinecone.IndexSchemaField{SparseVector: &sdkpinecone.SparseVectorField{}}
		},
		"missing status":     func(index *sdkpinecone.Index) { index.Status = nil },
		"not ready":          func(index *sdkpinecone.Index) { index.Status.Ready = false },
		"missing deployment": func(index *sdkpinecone.Index) { index.Deployment = nil },
		"pod index": func(index *sdkpinecone.Index) {
			index.Deployment.Managed = nil
			index.Deployment.Pod = &sdkpinecone.PodDeployment{}
		},
	} {
		t.Run(name, func(t *testing.T) {
			index := declaredIndex()
			mutate(index)
			var schema nativeSchema
			if err := schema.read(index, "documents"); !errors.Is(err, ErrIncompatibleIndex) {
				t.Fatal(err)
			}
		})
	}
	var schema nativeSchema
	if err := schema.read(nil, "documents"); !errors.Is(err, ErrIncompatibleIndex) {
		t.Fatal(err)
	}
}

func TestNativeScoresDelegateOnlyNormalizationToCore(t *testing.T) {
	for _, sample := range []struct {
		metric sdkpinecone.IndexMetric
		raw    float64
		want   vectorstore.Score
	}{
		{sdkpinecone.IndexMetricCosine, 0, vectorstore.ScoreFromCosineSimilarity(0)},
		{sdkpinecone.IndexMetricDotproduct, 10, vectorstore.ScoreFromInnerProduct(10)},
		{sdkpinecone.IndexMetricEuclidean, 4, vectorstore.ScoreFromDistance(4)},
	} {
		if score := (nativeSchema{metric: sample.metric}).score(sample.raw); score != sample.want {
			t.Fatalf("score=%v, want %v", score, sample.want)
		}
	}
	for _, raw := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		if err := (nativeSchema{metric: sdkpinecone.IndexMetricCosine}).score(raw).Validate(); err == nil {
			t.Fatal("nonfinite native score mapped to a valid score")
		}
	}
	if err := (nativeSchema{metric: sdkpinecone.IndexMetricEuclidean}).score(-1).Validate(); err == nil {
		t.Fatal("negative native distance mapped to a valid score")
	}
}

type observedClient struct {
	client     *sdkpinecone.Client
	connection *sdkpinecone.IndexConnection
	openErr    error
}

func (o *observedClient) DescribeIndex(ctx context.Context, name string) (*sdkpinecone.Index, error) {
	return o.client.DescribeIndex(ctx, name)
}

func (o *observedClient) Index(params sdkpinecone.NewIndexConnParams, options ...grpc.DialOption) (*sdkpinecone.IndexConnection, error) {
	if o.openErr != nil {
		return nil, o.openErr
	}
	var err error
	o.connection, err = o.client.Index(params, options...)
	return o.connection, err
}

func TestConstructionUsesNativeSDKPolicyAndOwnsOnlyOpenedConnection(t *testing.T) {
	for _, failure := range []string{"", "open error"} {
		t.Run(failure, func(t *testing.T) {
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			server := grpc.NewServer(grpc.UnknownServiceHandler(func(_ any, stream grpc.ServerStream) error {
				method, _ := grpc.MethodFromServerStream(stream)
				if method != "/VectorService/List" {
					return status.Error(codes.Unimplemented, "unexpected operation")
				}
				if receiveErr := stream.RecvMsg(&emptypb.Empty{}); receiveErr != nil {
					return receiveErr
				}
				return stream.SendMsg(&emptypb.Empty{})
			}))
			done := make(chan error, 1)
			go func() { done <- server.Serve(listener) }()
			t.Cleanup(func() {
				server.Stop()
				if serveErr := <-done; serveErr != nil && !errors.Is(serveErr, grpc.ErrServerStopped) {
					t.Error(serveErr)
				}
			})
			index := declaredIndex()
			index.Host = "http://" + listener.Addr().String()
			payload, err := jsonv2.Marshal(map[string]any{
				"tags": index.Tags, "name": index.Name, "host": index.Host, "status": map[string]any{"ready": true, "state": "Ready"},
				"schema":     map[string]any{"fields": map[string]any{"_values": map[string]any{"type": "dense_vector", "dimension": 2, "metric": "cosine"}}},
				"deployment": map[string]any{"deployment_type": "managed", "cloud": "aws", "region": "us-east-1"},
			})
			if err != nil {
				t.Fatal(err)
			}
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if version := r.Header.Get("X-Pinecone-Api-Version"); r.URL.Path != "/indexes/documents" || version != nativeAPIVersion {
					t.Errorf("unexpected native policy request: %s, API %q", r.URL.Path, version)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write(payload)
			}))
			defer httpServer.Close()
			client, err := sdkpinecone.NewClient(sdkpinecone.NewClientParams{ApiKey: "fixture", Host: httpServer.URL, RestClient: httpServer.Client()})
			if err != nil {
				t.Fatal(err)
			}
			observed := &observedClient{client: client}
			if failure == "open error" {
				observed.openErr = errNativeFailure
			}
			store, err := NewStore(t.Context(), StoreConfig{Client: observed, IndexName: index.Name, Space: fixtureSpace})
			if failure == "" {
				if err != nil || store == nil {
					t.Fatalf("store=%v error=%v", store, err)
				}
				if observed.connection.Namespace() != "" {
					t.Fatal("Scope changed native default namespace")
				}
				if err = store.Close(); err != nil {
					t.Fatal(err)
				}
			} else if err == nil || store != nil {
				t.Fatalf("failure invented a usable store: %v, %v", store, err)
			}
			if observed.connection != nil {
				if _, err = observed.connection.ListVectors(t.Context(), &sdkpinecone.ListVectorsRequest{}); err == nil {
					t.Fatal("opened connection remained live after close or constructor failure")
				}
			}
			if _, err = client.DescribeIndex(t.Context(), "documents"); err != nil {
				t.Fatalf("Store closed host client: %v", err)
			}
		})
	}
}

func TestConstructionReportsControlFailuresAndConfigErrors(t *testing.T) {
	for _, code := range []int{401, 403, 404, 500} {
		httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) }))
		client, err := sdkpinecone.NewClient(sdkpinecone.NewClientParams{ApiKey: "fixture", Host: httpServer.URL, RestClient: httpServer.Client()})
		if err != nil {
			t.Fatal(err)
		}
		config := StoreConfig{Client: client, IndexName: "documents", Space: fixtureSpace}
		store, err := NewStore(t.Context(), config)
		httpServer.Close()
		if err == nil || store != nil {
			t.Fatalf("HTTP %d invented native policy", code)
		}
	}
	var typedNil *observedClient
	valid := StoreConfig{Client: typedNil, IndexName: "documents", Space: fixtureSpace}
	if err := valid.Validate(); !errors.Is(err, ErrMissingClient) {
		t.Fatal(err)
	}
	valid.Client = &observedClient{}
	for _, mutate := range []func(*StoreConfig){
		func(config *StoreConfig) { config.IndexName = "" },
		func(config *StoreConfig) { config.Space = "" },
		func(config *StoreConfig) { config.Space = " wrong " },
		func(config *StoreConfig) { config.Namespace = "🙂" },
		func(config *StoreConfig) { config.Namespace = strings.Repeat("x", 513) },
	} {
		config := valid
		mutate(&config)
		if store, err := NewStore(t.Context(), config); err == nil || store != nil {
			t.Fatal("invalid config reached native client")
		}
	}
}
