package toolsearch_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	"github.com/Tangerg/scope/agent/interaction"
	"github.com/Tangerg/scope/agent/toolsearch"
	"github.com/Tangerg/scope/core/vectorstore"
)

type catalogEncoder struct {
	batches int
	failAt  int
	queries int
	query   *vectorstore.Query
	started chan struct{}
	release chan struct{}
}

func (*catalogEncoder) Space() vectorstore.SpaceID { return "tools" }

func (c *catalogEncoder) EncodeDocuments(ctx context.Context, texts []string) ([][]float64, error) {
	c.batches++
	if c.batches == c.failAt {
		return nil, errors.New("incomplete index")
	}
	if c.started != nil {
		close(c.started)
		select {
		case <-c.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	vectors := make([][]float64, len(texts))
	for i, text := range texts {
		vectors[i] = []float64{0, 1}
		if strings.Contains(text, "forecast") {
			vectors[i] = []float64{1, 0}
		}
	}
	return vectors, nil
}

func (c *catalogEncoder) EncodeQuery(_ context.Context, _ string, options vectorstore.SearchOptions) (*vectorstore.Query, error) {
	c.queries++
	if c.query != nil {
		return c.query, nil
	}
	return &vectorstore.Query{Space: c.Space(), Values: []float64{1, 0}, Options: options}, nil
}

func TestVectorSearchRejectsInvalidBindingsAndChangedQueryPolicy(t *testing.T) {
	encoder := new(catalogEncoder)
	for _, config := range []toolsearch.VectorSearcherConfig{{}, {Encoder: encoder, Limit: -1}, {Encoder: encoder, MinScore: 1.1}} {
		if search, err := toolsearch.NewVectorSearcher(config); err == nil || search != nil {
			t.Fatalf("admitted invalid binding: %+v", config)
		}
	}
	search := exampleValue(toolsearch.NewVectorSearcher(toolsearch.VectorSearcherConfig{Encoder: encoder, Limit: 1}))
	candidate := interaction.ToolCandidate{Name: "weather", Description: "forecast"}

	for _, query := range []*vectorstore.Query{
		{Space: encoder.Space(), Values: []float64{1, 0}, Options: vectorstore.SearchOptions{TopK: 2}},
		{Space: "other", Values: []float64{1, 0}, Options: vectorstore.SearchOptions{TopK: 1}},
		{Space: encoder.Space(), Values: []float64{1}, Options: vectorstore.SearchOptions{TopK: 1}},
	} {
		encoder.query = query
		if hits, err := search.Search(t.Context(), "rain", exampleValue(interaction.NewToolDirectory([]interaction.ToolCandidate{candidate}))); err == nil || len(hits) != 0 {
			t.Fatalf("accepted invalid query binding %+v", query)
		}
	}
}

func TestVectorSearchBindsEmbeddingsToExactCandidateSnapshot(t *testing.T) {
	encoder := new(catalogEncoder)
	search := exampleValue(toolsearch.NewVectorSearcher(toolsearch.VectorSearcherConfig{Encoder: encoder, Limit: 1, MinScore: 0.9}))
	source := []interaction.ToolCandidate{{Name: "archive"}, {Name: "weather", Description: "forecast"}}
	candidates := exampleValue(interaction.NewToolDirectory(source))
	for range 2 {
		hits, err := search.Search(t.Context(), "will it rain?", candidates)
		if err != nil || !slices.Equal(hits, []string{"weather"}) {
			t.Fatalf("hits %v, %v", hits, err)
		}
	}
	if encoder.batches != 1 || encoder.queries != 2 {
		t.Fatalf("catalog batches %d, queries %d", encoder.batches, encoder.queries)
	}
	source[1].Description = "past readings"
	candidates = exampleValue(interaction.NewToolDirectory(source))
	hits, err := search.Search(t.Context(), "will it rain?", candidates)
	if err != nil || len(hits) != 0 || encoder.batches != 2 {
		t.Fatalf("changed catalog returned %v after %d batches, %v", hits, encoder.batches, err)
	}
	search.ClearIndex()
	if _, err = search.Search(t.Context(), "will it rain?", candidates); err != nil || encoder.batches != 3 {
		t.Fatalf("evicted catalog reused its index: %d, %v", encoder.batches, err)
	}
	if _, err = search.Search(t.Context(), "will it rain?", interaction.ToolDirectory{}); err != nil || encoder.batches != 3 || encoder.queries != 4 {
		t.Fatalf("empty scope charged an embedding: %+v, %v", encoder, err)
	}
}

func TestVectorPublishesOnlyACompleteDirectory(t *testing.T) {
	encoder := &catalogEncoder{failAt: 2}
	search := exampleValue(toolsearch.NewVectorSearcher(toolsearch.VectorSearcherConfig{Encoder: encoder, MinScore: 0.9}))
	source := make([]interaction.ToolCandidate, 33)
	for i := range source {
		source[i].Name = fmt.Sprintf("tool_%02d", i)
	}
	source[32].Description = "forecast"
	candidates := exampleValue(interaction.NewToolDirectory(source))
	if hits, err := search.Search(t.Context(), "rain", candidates); err == nil || len(hits) != 0 {
		t.Fatalf("partial result escaped: %v, %v", hits, err)
	}
	hits, err := search.Search(t.Context(), "rain", candidates)
	if err != nil || !slices.Equal(hits, []string{source[32].Name}) || encoder.batches != 4 {
		t.Fatalf("retry returned %v after %d batches, %v", hits, encoder.batches, err)
	}
}

func TestVectorIndexBuildWaitHonorsCancellation(t *testing.T) {
	encoder := &catalogEncoder{started: make(chan struct{}), release: make(chan struct{})}
	search := exampleValue(toolsearch.NewVectorSearcher(toolsearch.VectorSearcherConfig{Encoder: encoder}))
	candidates := exampleValue(interaction.NewToolDirectory([]interaction.ToolCandidate{{Name: "weather", Description: "forecast"}}))
	done := make(chan error, 1)
	go func() {
		_, err := search.Search(t.Context(), "rain", candidates)
		done <- err
	}()
	<-encoder.started
	ctx, cancel := context.WithCancel(t.Context())
	waiter := make(chan error, 1)
	go func() {
		_, err := search.Search(ctx, "rain", candidates)
		waiter <- err
	}()
	cancel()
	err := <-waiter
	close(encoder.release)
	if firstErr := <-done; firstErr != nil || !errors.Is(err, context.Canceled) || encoder.batches != 1 {
		t.Fatalf("index owner %v, canceled waiter %v, builds %d", firstErr, err, encoder.batches)
	}
}

func TestClearIndexDetachesAnInFlightBuild(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		encoder := &catalogEncoder{started: make(chan struct{}), release: make(chan struct{})}
		search := exampleValue(toolsearch.NewVectorSearcher(toolsearch.VectorSearcherConfig{Encoder: encoder}))
		candidates := exampleValue(interaction.NewToolDirectory([]interaction.ToolCandidate{{Name: "weather", Description: "forecast"}}))
		done := make(chan error, 1)
		go func() {
			_, err := search.Search(t.Context(), "rain", candidates)
			done <- err
		}()
		<-encoder.started
		cleared := make(chan struct{})
		go func() {
			search.ClearIndex()
			close(cleared)
		}()
		synctest.Wait()
		select {
		case <-cleared:
		default:
			t.Error("index eviction waited for the encoder")
		}
		close(encoder.release)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		<-cleared
		encoder.started = nil
		got, err := search.Search(t.Context(), "rain", candidates)
		if err != nil || !slices.Equal(got, []string{"weather"}) || encoder.batches != 2 {
			t.Fatalf("hits=%v batches=%d err=%v", got, encoder.batches, err)
		}
	})
}

func TestPublishedDirectoryServesHitsDuringAnotherBuild(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		encoder := new(catalogEncoder)
		search := exampleValue(toolsearch.NewVectorSearcher(toolsearch.VectorSearcherConfig{Encoder: encoder, MinScore: 0.9}))
		active := exampleValue(interaction.NewToolDirectory([]interaction.ToolCandidate{{Name: "weather", Description: "forecast"}, {Name: "archive"}}))
		if got, err := search.Search(t.Context(), "rain", active); err != nil || !slices.Equal(got, []string{"weather"}) {
			t.Fatalf("prime: %v, %v", got, err)
		}
		pending := exampleValue(interaction.NewToolDirectory([]interaction.ToolCandidate{{Name: "archive", Description: "forecast"}}))
		encoder.started, encoder.release = make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			got, err := search.Search(t.Context(), "rain", pending)
			if err == nil && !slices.Equal(got, []string{"archive"}) {
				err = fmt.Errorf("wrong replacement scope: %v", got)
			}
			done <- err
		}()
		<-encoder.started
		same := exampleValue(interaction.NewToolDirectory([]interaction.ToolCandidate{active.At(1), active.At(0)}))
		ctx, cancel := context.WithCancel(t.Context())
		hit := make(chan error, 1)
		go func() {
			got, err := search.Search(ctx, "rain", same)
			if err == nil && !slices.Equal(got, []string{"weather"}) {
				err = fmt.Errorf("wrong active scope: %v", got)
			}
			hit <- err
		}()
		synctest.Wait()
		cancel()
		activeErr := <-hit
		close(encoder.release)
		if err := <-done; err != nil || activeErr != nil || encoder.batches != 2 {
			t.Fatalf("cache hit: %v, replacement: %v, builds: %d", activeErr, err, encoder.batches)
		}
	})
}
