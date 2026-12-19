package inmemory_test

import (
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/inmemory"
)

func mustPair(t testing.TB, left, right []float64) inmemory.Pair {
	t.Helper()
	pair, err := inmemory.NewPair(left, right)
	if err != nil {
		t.Fatal(err)
	}
	return pair
}

func TestSimilarityFunctionsShareTheNormalizedContract(t *testing.T) {
	strategies := map[string]inmemory.Similarity{
		"cosine":      inmemory.Pair.Cosine,
		"dot product": inmemory.Pair.DotProduct,
		"euclidean":   inmemory.Pair.Euclidean,
	}
	vectors := [][2][]float64{
		{{1, 0, 0}, {1, 0, 0}},
		{{1, 0, 0}, {0, 1, 0}},
		{{1, 0, 0}, {-1, 0, 0}},
		{{0.5, 0.5}, {0.25, 0.75}},
		{{1000, -1000}, {-1000, 1000}},
	}
	for name, strategy := range strategies {
		t.Run(name, func(t *testing.T) {
			for _, pair := range vectors {
				score := strategy(mustPair(t, pair[0], pair[1]))
				if err := score.Validate(); err != nil {
					t.Fatalf("%v vs %v scored %v: %v", pair[0], pair[1], score, err)
				}
				if reversed := strategy(mustPair(t, pair[1], pair[0])); reversed != score {
					t.Fatalf("%v vs %v is not symmetric: %v != %v", pair[0], pair[1], score, reversed)
				}
			}
			query, near, far := []float64{1, 0}, []float64{0.9, 0.1}, []float64{-1, 0}
			if strategy(mustPair(t, query, near)) <= strategy(mustPair(t, query, far)) {
				t.Fatal("the closer vector did not rank higher")
			}
		})
	}
}

func TestPairRejectsMismatchedOrNonFiniteVectors(t *testing.T) {
	if _, err := inmemory.NewPair([]float64{1, 2}, []float64{1}); !errors.Is(err, vectorstore.ErrIncompatibleSpace) {
		t.Fatalf("mismatched vectors: %v", err)
	}
	for _, value := range []float64{math.NaN(), math.Inf(1), math.Inf(-1)} {
		invalid, zero := []float64{value}, []float64{0}
		if _, err := inmemory.NewPair(invalid, zero); !errors.Is(err, vector.ErrInvalidCoordinates) {
			t.Errorf("invalid left %g: %v", value, err)
		}
		if _, err := inmemory.NewPair(zero, invalid); !errors.Is(err, vector.ErrInvalidCoordinates) {
			t.Errorf("invalid right %g: %v", value, err)
		}
	}
}

func TestSimilarityRetainsEmptyVectorIdentities(t *testing.T) {
	pair := mustPair(t, nil, nil)
	if score := pair.Cosine(); score != 0 {
		t.Fatalf("empty cosine score = %v", score)
	}
	if score := pair.DotProduct(); score != vectorstore.ScoreFromInnerProduct(0) {
		t.Fatalf("empty inner product score = %v", score)
	}
	if score := pair.Euclidean(); score != vectorstore.ScoreFromDistance(0) {
		t.Fatalf("empty Euclidean distance score = %v", score)
	}
}

func TestCosineSimilarityPreservesScaleAndDirection(t *testing.T) {
	for name, scale := range map[string]float64{
		"ordinary": 1, "large": 1e200, "small": 1e-200,
		"largest": math.MaxFloat64, "smallest": math.SmallestNonzeroFloat64,
	} {
		t.Run(name, func(t *testing.T) {
			left := []float64{scale, scale}
			for direction, testCase := range map[string]struct {
				right []float64
				want  float64
			}{
				"parallel":   {right: []float64{1, 1}, want: 1},
				"orthogonal": {right: []float64{-1, 1}, want: 0.5},
				"opposite":   {right: []float64{-1, -1}, want: 0},
				"zero":       {right: []float64{0, 0}, want: 0.5},
			} {
				t.Run(direction, func(t *testing.T) {
					got := mustPair(t, left, testCase.right).Cosine()
					if err := got.Validate(); err != nil || math.Abs(float64(got)-testCase.want) > 1e-15 {
						t.Fatalf("score = %g (%v), want %g", got, err, testCase.want)
					}
				})
			}
		})
	}
}

func TestEuclideanSimilarityPreservesRepresentableScores(t *testing.T) {
	for name, testCase := range map[string]struct {
		left, right []float64
		want        float64
	}{
		"large distance": {left: []float64{1e200}, right: []float64{0}, want: 1e-200},
		"opposite limits": {
			left: []float64{math.MaxFloat64}, right: []float64{-math.MaxFloat64}, want: (1 / math.MaxFloat64) / 2,
		},
		"shared large coordinate": {
			left: []float64{math.MaxFloat64, 1}, right: []float64{math.MaxFloat64, 0}, want: 0.5,
		},
		"small distance": {left: []float64{1e-200}, right: []float64{0}, want: 1},
		"same vector":    {left: []float64{1, 2, 3}, right: []float64{1, 2, 3}, want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			got := mustPair(t, testCase.left, testCase.right).Euclidean()
			if err := got.Validate(); err != nil || math.Abs(float64(got)/testCase.want-1) > 1e-14 {
				t.Fatalf("score = %g (%v), want %g", got, err, testCase.want)
			}
		})
	}
}

func TestDotProductSimilarityNormalizesAfterCancellation(t *testing.T) {
	for name, testCase := range map[string]struct {
		left, right []float64
		want        vectorstore.Score
	}{
		"positive overflow": {left: []float64{1e200}, right: []float64{1e200}, want: 1},
		"negative overflow": {left: []float64{1e200}, right: []float64{-1e200}, want: 0},
		"cancellation": {
			left:  []float64{math.MaxFloat64, math.MaxFloat64},
			right: []float64{math.MaxFloat64, -math.MaxFloat64}, want: 0.5,
		},
		"residual after cancellation": {
			left:  []float64{math.MaxFloat64, 1, math.MaxFloat64},
			right: []float64{math.MaxFloat64, 1, -math.MaxFloat64}, want: vectorstore.ScoreFromInnerProduct(1),
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := mustPair(t, testCase.left, testCase.right).DotProduct()
			if got != testCase.want {
				t.Fatalf("score = %g, want %g", got, testCase.want)
			}
		})
	}
}

func TestStoreSearchPreservesCosineAcrossEmbeddingScales(t *testing.T) {
	for name, scale := range map[string]float64{"ordinary": 1, "large": 1e200, "small": 1e-200} {
		t.Run(name, func(t *testing.T) {
			store, err := inmemory.NewStore(t.Context(), inmemory.StoreConfig{Space: testSpace, Dimensions: 2})
			if err != nil {
				t.Fatal(err)
			}
			coords := []float64{scale, scale}
			rec := vectorstore.Record{Document: mustDoc(t, "self", "same", nil), Values: coords}
			if upsertErr := store.Upsert(t.Context(), &vectorstore.Batch{Space: testSpace, Records: []vectorstore.Record{rec}}); upsertErr != nil {
				t.Fatal(upsertErr)
			}
			got, err := search(store, t.Context(), &vectorstore.Query{
				Space: testSpace, Values: coords, Options: vectorstore.SearchOptions{MinScore: 1},
			})
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].Document.ID != "self" {
				t.Fatalf("self search returned %v, want the indexed document", got)
			}
		})
	}
}

func TestSearchScoresImmutableVectorsConcurrently(t *testing.T) {
	var calls atomic.Int64
	similarity := func(pair inmemory.Pair) vectorstore.Score {
		calls.Add(1)
		return pair.Cosine()
	}
	store, err := inmemory.NewStore(t.Context(), inmemory.StoreConfig{Space: testSpace, Dimensions: 4, Similarity: similarity})
	if err != nil {
		t.Fatal(err)
	}
	indexDocuments(t, store, mustDoc(t, "a", "alpha", nil), mustDoc(t, "b", "beta", nil), mustDoc(t, "c", "gamma", nil))

	first, err := search(store, t.Context(), &vectorstore.Query{Space: testSpace, Values: vectorFor("alpha")})
	if err != nil || len(first) == 0 {
		t.Fatalf("baseline search: %v results, %v", len(first), err)
	}

	var wg sync.WaitGroup
	for range 32 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := search(store, t.Context(), &vectorstore.Query{Space: testSpace, Values: vectorFor("alpha")})
			if err != nil {
				t.Error(err)
				return
			}
			if len(got) != len(first) || got[0].Document.ID != first[0].Document.ID || got[0].Score != first[0].Score {
				t.Errorf("concurrent search diverged from baseline %q/%v", first[0].Document.ID, first[0].Score)
			}
		}()
	}
	wg.Wait()
	if calls.Load() == 0 {
		t.Fatal("similarity was never consulted")
	}
}

func BenchmarkDotProductSimilarity(b *testing.B) {
	left, right := make([]float64, 1536), make([]float64, 1536)
	for index := range left {
		left[index] = float64(index%17-8) / 256
		right[index] = float64(index%13-6) / 256
	}
	pair := mustPair(b, left, right)
	b.ReportAllocs()
	for b.Loop() {
		pair.DotProduct()
	}
}

func TestPairRetainsOnlyAdmittedCoordinates(t *testing.T) {
	left, right := []float64{1, 0}, []float64{0, 2}
	standalone := mustPair(t, left, right)
	var retained inmemory.Pair
	s, err := inmemory.NewStore(t.Context(), inmemory.StoreConfig{
		Space: testSpace, Dimensions: 2,
		Similarity: func(pair inmemory.Pair) vectorstore.Score {
			retained = pair
			return pair.Cosine()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	record := vectorstore.Record{Document: mustDoc(t, "one", "one", nil), Values: right}
	if err = s.Upsert(t.Context(), &vectorstore.Batch{Space: testSpace, Records: []vectorstore.Record{record}}); err != nil {
		t.Fatal(err)
	}
	right[0] = math.NaN()
	hits, err := search(s, t.Context(), &vectorstore.Query{Space: testSpace, Values: left})
	if err != nil || len(hits) != 1 || hits[0].Score != .5 {
		t.Fatalf("stored comparison = %v, %v", hits, err)
	}
	left[0] = math.NaN()
	s.Clear()
	for name, pair := range map[string]inmemory.Pair{"standalone": standalone, "retained": retained} {
		if pair.Len() != 2 {
			t.Fatalf("%s width = %d", name, pair.Len())
		}
		a, b := pair.At(0)
		c, d := pair.At(1)
		if a != 1 || b != 0 || c != 0 || d != 2 || pair.Cosine() != .5 {
			t.Fatalf("%s coordinates = (%g,%g), (%g,%g)", name, a, b, c, d)
		}
	}
}
