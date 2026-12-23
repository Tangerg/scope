package inmemory

import (
	"math"
	"math/big"
	"math/bits"
	"slices"

	"github.com/Tangerg/scope/core/vector"
	"github.com/Tangerg/scope/core/vectorstore"
)

// Similarity scores a pair of vectors in [0, 1]. It must be symmetric,
// deterministic, and safe for concurrent use. [Pair.DotProduct] as a method
// expression is a Similarity.
type Similarity func(Pair) vectorstore.Score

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

// Pair holds two finite vectors of the same length.
type Pair struct {
	left, right embedding
}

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

// At returns both coordinates at i. In a store the query comes first.
func (p Pair) At(i int) (float64, float64) { return p.left.values[i], p.right.values[i] }

// Cosine maps the cosine c to (1+c)/2. A zero vector scores 0.5, because it has
// no direction. The empty pair scores zero.
func (p Pair) Cosine() vectorstore.Score {
	if p.Len() == 0 {
		return 0
	}
	left, right := p.left.values, p.right.values
	leftScale, rightScale := p.left.scale, p.right.scale
	if leftScale == 0 || rightScale == 0 {
		return vectorstore.ScoreFromCosineSimilarity(0)
	}
	var dot, magA, magB float64
	for index := range left {
		a, b := left[index]/leftScale, right[index]/rightScale
		dot += a * b
		magA += a * a
		magB += b * b
	}
	return vectorstore.ScoreFromCosineSimilarity(dot / math.Sqrt(magA*magB))
}

// DotProduct maps the inner product with [vectorstore.ScoreFromInnerProduct].
// The product is exact until that conversion.
func (p Pair) DotProduct() vectorstore.Score {
	left, right := p.left.values, p.right.values
	_, largestExponent := math.Frexp(math.MaxFloat64)
	_, smallestExponent := math.Frexp(math.SmallestNonzeroFloat64)
	exactPrecision := uint(2*(largestExponent-smallestExponent+1) + bits.Len(uint(len(left))))
	var a, b, product big.Float
	product.SetPrec(exactPrecision)
	sum := new(big.Float).SetPrec(exactPrecision)
	next := new(big.Float).SetPrec(exactPrecision)
	for index := range left {
		next.Add(sum, product.Mul(a.SetFloat64(left[index]), b.SetFloat64(right[index])))
		sum, next = next, sum
	}
	dot, _ := sum.Float64()
	if math.IsInf(dot, 1) {
		return 1
	}
	if math.IsInf(dot, -1) {
		return 0
	}
	return vectorstore.ScoreFromInnerProduct(dot)
}

// Euclidean maps the distance d to 1/(1+d).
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
	inverseScale := math.Ldexp(1, -exponent)
	return vectorstore.Score(inverseScale / (inverseScale + distance))
}
