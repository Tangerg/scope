package vectorstore_test

import (
	"math"
	"testing"

	"github.com/Tangerg/scope/core/vectorstore"
)

func TestScoreNormalization(t *testing.T) {
	tests := []struct {
		name string
		got  vectorstore.Score
		want vectorstore.Score
	}{
		{"opposite similarity", vectorstore.ScoreFromCosineSimilarity(-1), 0},
		{"orthogonal similarity", vectorstore.ScoreFromCosineSimilarity(0), 0.5},
		{"identical similarity", vectorstore.ScoreFromCosineSimilarity(1), 1},
		{"identical distance", vectorstore.ScoreFromCosineDistance(0), 1},
		{"orthogonal distance", vectorstore.ScoreFromCosineDistance(1), 0.5},
		{"opposite distance", vectorstore.ScoreFromCosineDistance(2), 0},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if test.got != test.want {
				t.Fatalf("score = %v, want %v", test.got, test.want)
			}
		})
	}
}

func TestDistanceNormalizationIsMonotonic(t *testing.T) {
	if got := vectorstore.ScoreFromDistance(0); got != 1 {
		t.Fatalf("exact-match score = %v, want 1", got)
	}
	if near, far := vectorstore.ScoreFromDistance(1), vectorstore.ScoreFromDistance(2); near <= far {
		t.Fatalf("near score %v must exceed far score %v", near, far)
	}
}

func TestInnerProductNormalizationCentersOrthogonalVectors(t *testing.T) {
	for product, want := range map[float64]vectorstore.Score{
		0: 0.5, 1: 0.75, -1: 0.25, math.MaxFloat64: 1, -math.MaxFloat64: 0,
	} {
		if got := vectorstore.ScoreFromInnerProduct(product); math.Abs(float64(got-want)) > 1e-300 {
			t.Fatalf("score of %v = %v, want %v", product, got, want)
		}
	}
}

// Stores rank by score alone, so native values an engine can tell apart must
// never score the same or in the opposite order.
func TestScoresKeepTheOrderOfAdjacentNativeValues(t *testing.T) {
	for _, magnitude := range []float32{0.001, 0.5, 1, 40, 768, 1e5, 1e8} {
		next := math.Nextafter32(magnitude, math.MaxFloat32)
		near, far := float64(magnitude), float64(next)
		if vectorstore.ScoreFromInnerProduct(far) <= vectorstore.ScoreFromInnerProduct(near) {
			t.Fatalf("inner products %v and %v lost their order", near, far)
		}
		if vectorstore.ScoreFromInnerProduct(-far) >= vectorstore.ScoreFromInnerProduct(-near) {
			t.Fatalf("inner products %v and %v lost their order", -near, -far)
		}
		if vectorstore.ScoreFromDistance(far) >= vectorstore.ScoreFromDistance(near) {
			t.Fatalf("distances %v and %v lost their order", near, far)
		}
	}
}

func TestNonFiniteScoresRemainInvalid(t *testing.T) {
	for _, score := range []vectorstore.Score{
		vectorstore.ScoreFromValue(math.Inf(1)),
		vectorstore.ScoreFromDistance(math.Inf(1)),
		vectorstore.ScoreFromInnerProduct(math.Inf(1)),
	} {
		if !math.IsNaN(score.Float64()) {
			t.Fatalf("score = %v, want NaN", score)
		}
	}
}

func TestImpossibleNativeDistancesNeverProduceSuccessfulMatches(t *testing.T) {
	for _, s := range []vectorstore.Score{
		vectorstore.ScoreFromDistance(-1), vectorstore.ScoreFromCosineDistance(-0.002),
		vectorstore.ScoreFromCosineDistance(2.002), vectorstore.ScoreFromCosineSimilarity(-2),
		vectorstore.ScoreFromCosineSimilarity(1.002), vectorstore.ScoreFromCosineSimilarity(math.NaN()),
		vectorstore.ScoreFromCosineDistance(math.Inf(-1)),
	} {
		if err := s.Validate(); err == nil {
			t.Fatalf("invalid metric became valid ranking %g", s)
		}
	}
}

// Engines measure cosine in float32, so an exact duplicate can land one
// rounding step past an endpoint; that is the endpoint, not a broken metric.
func TestCosineRoundingAtTheEndpointsMapsToTheEndpoint(t *testing.T) {
	for _, test := range []struct {
		name string
		got  vectorstore.Score
		want vectorstore.Score
	}{
		{"similarity above one", vectorstore.ScoreFromCosineSimilarity(float64(math.Nextafter32(1, 2))), 1},
		{"similarity below minus one", vectorstore.ScoreFromCosineSimilarity(float64(math.Nextafter32(-1, -2))), 0},
		{"negative distance", vectorstore.ScoreFromCosineDistance(-1e-7), 1},
		{"distance above two", vectorstore.ScoreFromCosineDistance(2 + 1e-7), 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.got != test.want {
				t.Fatalf("score = %v, want %v", test.got, test.want)
			}
		})
	}
}
