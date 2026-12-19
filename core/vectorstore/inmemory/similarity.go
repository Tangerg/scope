package inmemory

import (
	"math"
	"math/big"
	"math/bits"
	"slices"

	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
)

// Similarity scores a pair in [0, 1]. Implementations must be symmetric,
// deterministic and safe for concurrent queries. A callback may retain
// the immutable pair. Use a method expression such as [Pair.DotProduct]
// for a built-in metric.
type Similarity func(Pair) vectorstore.Score

// The largest absolute coordinate supplies the scale for both cosine and
// Euclidean comparisons. It cannot change after admission.
type embedding struct {
	values []float64
	scale  float64
}

func measure(values []float64) embedding {
	v := embedding{values: values}
	for _, x := range values {
		v.scale = max(v.scale, math.Abs(x))
	}
	return v
}

// Pair owns two finite vectors of the same length. Its zero value is the empty pair.
type Pair struct {
	left, right embedding
}

// NewPair snapshots the coordinates for standalone scoring. A store admits
// each record and query once and shares them across all comparisons.
func NewPair(left, right vector.Coordinates[float64]) (Pair, error) {
	if err := vectorstore.RequireWidth(right, len(left)); err != nil {
		return Pair{}, err
	}
	if len(left) == 0 {
		return Pair{}, nil
	}
	if err := left.Validate(); err != nil {
		return Pair{}, err
	}
	if err := right.Validate(); err != nil {
		return Pair{}, err
	}
	return Pair{left: measure(slices.Clone(left)), right: measure(slices.Clone(right))}, nil
}

func (p Pair) Len() int { return len(p.left.values) }

// At returns both coordinates at i, with the query first for store comparisons.
func (p Pair) At(i int) (float64, float64) { return p.left.values[i], p.right.values[i] }

// Cosine maps cos(θ) to (1+cos(θ))/2. A zero vector has no direction
// and scores 0.5. The empty pair scores zero.
func (p Pair) Cosine() vectorstore.Score {
	if p.Len() == 0 {
		return 0
	}
	left, right := p.left.values, p.right.values
	leftScale, rightScale := p.left.scale, p.right.scale
	if leftScale == 0 || rightScale == 0 {
		return vectorstore.ScoreFromCosineSimilarity(0)
	}
	// Independent scales cancel in cosine without squaring the original range.
	var dot, magA, magB float64
	for index := range left {
		a, b := left[index]/leftScale, right[index]/rightScale
		dot += a * b
		magA += a * a
		magB += b * b
	}
	// Scaled squared norms are bounded by the dimension. Taking one square
	// root keeps an exact self match at the inclusive maximum score.
	return vectorstore.ScoreFromCosineSimilarity(dot / math.Sqrt(magA*magB))
}

// DotProduct maps the unbounded inner product monotonically into
// the common score range when vector magnitude is meaningful. Products and
// their sum retain their exact values until the final score conversion.
func (p Pair) DotProduct() vectorstore.Score {
	left, right := p.left.values, p.right.values
	_, largestExponent := math.Frexp(math.MaxFloat64)
	_, smallestExponent := math.Frexp(math.SmallestNonzeroFloat64)
	// Every finite float64 product fits this binary range. The count supplies
	// carry bits, so cancellation cannot discard any product's low bits.
	precision := uint(2*(largestExponent-smallestExponent+1) + bits.Len(uint(len(left))))
	var a, b, product big.Float
	product.SetPrec(precision)
	sum := new(big.Float).SetPrec(precision)
	next := new(big.Float).SetPrec(precision)
	for index := range left {
		next.Add(sum, product.Mul(a.SetFloat64(left[index]), b.SetFloat64(right[index])))
		sum, next = next, sum
	}
	dot, _ := sum.Float64()
	// A finite exact sum beyond float64 already rounds the logistic score to
	// its endpoint. Individual overflowing products must cancel before this.
	if math.IsInf(dot, 1) {
		return 1
	}
	if math.IsInf(dot, -1) {
		return 0
	}
	return vectorstore.ScoreFromInnerProduct(dot)
}

// Euclidean maps distance d to 1/(1+d), preserving magnitude differences.
func (p Pair) Euclidean() vectorstore.Score {
	left, right := p.left.values, p.right.values
	scale := max(p.left.scale, p.right.scale)
	_, exponent := math.Frexp(scale)
	var distance float64
	for index := range left {
		difference := math.Ldexp(left[index], -exponent) - math.Ldexp(right[index], -exponent)
		distance = math.Hypot(distance, difference)
	}
	if exponent <= 0 {
		return vectorstore.ScoreFromDistance(math.Ldexp(distance, exponent))
	}
	// Divide the score formula by the scale so the original distance need not
	// fit in float64. Binary scaling also preserves nearby large coordinates.
	inverseScale := math.Ldexp(1, -exponent)
	return vectorstore.Score(inverseScale / (inverseScale + distance))
}
