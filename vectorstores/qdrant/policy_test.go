package qdrant

import (
	"context"
	"errors"
	"math"
	"testing"

	sdkqdrant "github.com/qdrant/go-client/qdrant"

	"github.com/Tangerg/scope/core/vectorstore"
)

type policyClient struct {
	APIClient
	info    *sdkqdrant.CollectionInfo
	names   []string
	failure error
}

func (p *policyClient) ListCollections(context.Context) ([]string, error) { return p.names, p.failure }

func (p *policyClient) GetCollectionInfo(context.Context, string) (*sdkqdrant.CollectionInfo, error) {
	return p.info, p.failure
}

func (p *policyClient) ScrollAndOffset(context.Context, *sdkqdrant.ScrollPoints) ([]*sdkqdrant.RetrievedPoint, *sdkqdrant.PointId, error) {
	return nil, nil, p.failure
}

func TestNativeCollectionPolicyHasNoConfiguredMetricOrDimension(t *testing.T) {
	for _, metric := range []sdkqdrant.Distance{sdkqdrant.Distance_Cosine, sdkqdrant.Distance_Dot, sdkqdrant.Distance_Euclid, sdkqdrant.Distance_Manhattan} {
		client := &policyClient{info: collectionInfo(metric, 2), names: []string{"documents"}}
		store, err := NewStore(t.Context(), StoreConfig{Client: client, CollectionName: "documents", Space: fixtureSpace})
		if err != nil || store.schema.dimensions != 2 || store.schema.metric != metric {
			t.Fatalf("store=%v err=%v", store, err)
		}
	}
	for name, mutate := range map[string]func(*sdkqdrant.CollectionInfo){
		"missing config": func(info *sdkqdrant.CollectionInfo) { info.Config = nil },
		"missing vector": func(info *sdkqdrant.CollectionInfo) { info.Config.Params.VectorsConfig = nil },
		"zero dimension": func(info *sdkqdrant.CollectionInfo) { info.Config.Params.VectorsConfig.GetParams().Size = 0 },
		"overflow dimension": func(info *sdkqdrant.CollectionInfo) {
			info.Config.Params.VectorsConfig.GetParams().Size = math.MaxUint64
		},
		"unknown metric": func(info *sdkqdrant.CollectionInfo) {
			info.Config.Params.VectorsConfig.GetParams().Distance = sdkqdrant.Distance_UnknownDistance
		},
		"FLOAT16": func(info *sdkqdrant.CollectionInfo) {
			info.Config.Params.VectorsConfig.GetParams().Datatype = new(sdkqdrant.Datatype_Float16)
		},
		"named vector": func(info *sdkqdrant.CollectionInfo) {
			info.Config.Params.VectorsConfig = sdkqdrant.NewVectorsConfigMap(map[string]*sdkqdrant.VectorParams{"named": {Size: 2, Distance: sdkqdrant.Distance_Cosine}})
		},
		"multivector": func(info *sdkqdrant.CollectionInfo) {
			info.Config.Params.VectorsConfig.GetParams().MultivectorConfig = &sdkqdrant.MultiVectorConfig{}
		},
		"custom sharding": func(info *sdkqdrant.CollectionInfo) {
			info.Config.Params.ShardingMethod = new(sdkqdrant.ShardingMethod_Custom)
		},
	} {
		t.Run(name, func(t *testing.T) {
			info := collectionInfo(sdkqdrant.Distance_Cosine, 2)
			mutate(info)
			var schema nativeSchema
			if err := schema.read(info); !errors.Is(err, ErrIncompatibleCollection) {
				t.Fatal(err)
			}
		})
	}
	var schema nativeSchema
	if err := schema.read(nil); !errors.Is(err, ErrIncompatibleCollection) {
		t.Fatal(err)
	}
}

func TestConstructionRejectsMissingPolicyAndInvalidConfig(t *testing.T) {
	client := &policyClient{info: collectionInfo(sdkqdrant.Distance_Cosine, 2), names: []string{"documents"}}
	config := StoreConfig{Client: client, CollectionName: "documents", Space: fixtureSpace}
	for _, mutate := range []func(*StoreConfig){func(c *StoreConfig) { c.Client = (*policyClient)(nil) }, func(c *StoreConfig) { c.CollectionName = "" }, func(c *StoreConfig) { c.Space = "" }, func(c *StoreConfig) { c.Space = "different" }} {
		candidate := config
		mutate(&candidate)
		if store, err := NewStore(t.Context(), candidate); err == nil || store != nil {
			t.Fatal("invalid config reached native API")
		}
	}
	config.CollectionName = "alias"
	if store, err := NewStore(t.Context(), config); !errors.Is(err, ErrIncompatibleCollection) || store != nil {
		t.Fatalf("alias became a concrete collection: %v", err)
	}
	config.CollectionName = "documents"
	client.failure = errors.New("native policy denied")
	if store, err := NewStore(t.Context(), config); !errors.Is(err, client.failure) || store != nil {
		t.Fatalf("control failure invented schema: %v", err)
	}
}

func TestNativeScoreDelegatesOnlyNormalizationToCore(t *testing.T) {
	for _, sample := range []struct {
		metric sdkqdrant.Distance
		raw    float64
		want   vectorstore.Score
	}{{sdkqdrant.Distance_Cosine, 1, 1}, {sdkqdrant.Distance_Dot, 0, 0.5}, {sdkqdrant.Distance_Euclid, 4, 0.2}, {sdkqdrant.Distance_Manhattan, 3, 0.25}} {
		if got := (nativeSchema{metric: sample.metric}).score(sample.raw); got != sample.want {
			t.Fatalf("score=%v, want %v", got, sample.want)
		}
	}
	for _, raw := range []float64{math.NaN(), math.Inf(1)} {
		if err := (nativeSchema{metric: sdkqdrant.Distance_Cosine}).score(raw).Validate(); err == nil {
			t.Fatal("nonfinite native score mapped to a valid score")
		}
	}
	if err := (nativeSchema{metric: sdkqdrant.Distance_Euclid}).score(-1).Validate(); err == nil {
		t.Fatal("negative native distance mapped to a valid score")
	}
}
