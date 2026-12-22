package postgres

import (
	"math"
	"testing"
)

func TestNativeVectorAndScoreContracts(t *testing.T) {
	for _, metric := range []DistanceMetric{DistanceCosine, DistanceL2, DistanceIP} {
		for _, vector := range [][]float64{{1}, {math.MaxFloat64, 0}, {math.NaN(), 0}, {math.Inf(1), 0}} {
			if _, err := metric.vector(vector, 2); err == nil {
				t.Fatalf("%s accepted %v", metric, vector)
			}
		}
	}
	for _, zero := range [][]float64{{0, 0}, {math.SmallestNonzeroFloat64, 0}} {
		if _, err := DistanceCosine.vector(zero, 2); err == nil {
			t.Fatalf("cosine accepted %v, which has no single-precision direction", zero)
		}
		if _, err := DistanceL2.vector(zero, 2); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDistanceMetricNativeProjection(t *testing.T) {
	for _, tc := range []struct {
		metric            DistanceMetric
		operator, opclass string
	}{
		{DistanceCosine, "<=>", "vector_cosine_ops"},
		{DistanceL2, "<->", "vector_l2_ops"},
		{DistanceIP, "<#>", "vector_ip_ops"},
	} {
		if !tc.metric.Valid() || tc.metric.String() != string(tc.metric) || tc.metric.Operator() != tc.operator || tc.metric.IndexOpClass() != tc.opclass {
			t.Fatalf("invalid native projection for %s", tc.metric)
		}
		if near, far := tc.metric.score(0.25), tc.metric.score(0.5); near <= far {
			t.Fatalf("%s scores a nearer row %v and a farther one %v", tc.metric, near, far)
		}
		vector, err := tc.metric.vector([]float64{1, 0}, 2)
		if err != nil || vector.String() != "[1,0]" {
			t.Fatalf("%s vector = %s, %v", tc.metric, vector.String(), err)
		}
	}
	if DistanceMetric("unknown").Valid() {
		t.Fatal("unknown metric accepted")
	}
}
