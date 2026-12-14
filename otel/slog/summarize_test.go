package slog

import (
	"fmt"
	stdslog "log/slog"
	"testing"

	otellog "go.opentelemetry.io/otel/log"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestSummarizeRendersEveryAggregation(t *testing.T) {
	exporter := NewMetricExporter(stdslog.Default())
	cases := map[string]struct {
		data metricdata.Aggregation
		want string
	}{
		"int sum": {
			data: metricdata.Sum[int64]{DataPoints: []metricdata.DataPoint[int64]{{Value: 2}, {Value: 3}}},
			want: "sum=5 points=2",
		},
		"float sum": {
			data: metricdata.Sum[float64]{DataPoints: []metricdata.DataPoint[float64]{{Value: 1.5}, {Value: 0.5}}},
			want: "sum=2 points=2",
		},
		"int gauge": {
			data: metricdata.Gauge[int64]{DataPoints: []metricdata.DataPoint[int64]{{Value: 1}, {Value: 7}}},
			want: "gauge=7 points=2",
		},
		"float gauge": {
			data: metricdata.Gauge[float64]{DataPoints: []metricdata.DataPoint[float64]{{Value: 2.5}}},
			want: "gauge=2.5 points=1",
		},
		"empty gauge": {
			data: metricdata.Gauge[int64]{},
			want: "gauge=<none>",
		},
		"int histogram": {
			data: metricdata.Histogram[int64]{DataPoints: []metricdata.HistogramDataPoint[int64]{
				{Count: 2, Sum: 10},
				{Count: 3, Sum: 5},
			}},
			want: "hist count=5 sum=15 points=2",
		},
		"float histogram": {
			data: metricdata.Histogram[float64]{DataPoints: []metricdata.HistogramDataPoint[float64]{
				{Count: 1, Sum: 2.5},
			}},
			want: "hist count=1 sum=2.5 points=1",
		},
		"int exponential histogram": {
			data: metricdata.ExponentialHistogram[int64]{DataPoints: []metricdata.ExponentialHistogramDataPoint[int64]{
				{Count: 2, Sum: 10},
				{Count: 3, Sum: 5},
			}},
			want: "exp_hist count=5 sum=15 points=2",
		},
		"float exponential histogram": {
			data: metricdata.ExponentialHistogram[float64]{DataPoints: []metricdata.ExponentialHistogramDataPoint[float64]{
				{Count: 1, Sum: 2.5},
			}},
			want: "exp_hist count=1 sum=2.5 points=1",
		},
		"summary": {
			data: metricdata.Summary{DataPoints: []metricdata.SummaryDataPoint{
				{Count: 2, Sum: 1.5},
				{Count: 3, Sum: 5},
			}},
			want: "summary count=5 sum=6.5 points=2",
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			got, err := exporter.summarize(testCase.data)
			if err != nil {
				t.Fatal(err)
			}
			if got != testCase.want {
				t.Fatalf("summarize = %q, want %q", got, testCase.want)
			}
		})
	}
}

func TestSelectorsDeferToTheSDK(t *testing.T) {
	exporter := NewMetricExporter(stdslog.Default())
	kinds := []sdkmetric.InstrumentKind{
		sdkmetric.InstrumentKindCounter,
		sdkmetric.InstrumentKindUpDownCounter,
		sdkmetric.InstrumentKindHistogram,
		sdkmetric.InstrumentKindGauge,
		sdkmetric.InstrumentKindObservableCounter,
		sdkmetric.InstrumentKindObservableUpDownCounter,
		sdkmetric.InstrumentKindObservableGauge,
	}
	for _, kind := range kinds {
		if got, want := exporter.Temporality(kind), sdkmetric.DefaultTemporalitySelector(kind); got != want {
			t.Errorf("Temporality(%v) = %v, want the SDK default %v", kind, got, want)
		}
		got := exporter.Aggregation(kind)
		want := sdkmetric.DefaultAggregationSelector(kind)
		if fmt.Sprintf("%#v", got) != fmt.Sprintf("%#v", want) {
			t.Errorf("Aggregation(%v) = %#v, want the SDK default %#v", kind, got, want)
		}
	}
}

func TestSeverityMapsOntoTheNearestSlogLevel(t *testing.T) {
	cases := map[otellog.Severity]stdslog.Level{
		otellog.SeverityUndefined: stdslog.LevelDebug,
		otellog.SeverityTrace:     stdslog.LevelDebug,
		otellog.SeverityDebug:     stdslog.LevelDebug,
		otellog.SeverityDebug4:    stdslog.LevelDebug,
		otellog.SeverityInfo:      stdslog.LevelInfo,
		otellog.SeverityInfo4:     stdslog.LevelInfo,
		otellog.SeverityWarn:      stdslog.LevelWarn,
		otellog.SeverityWarn4:     stdslog.LevelWarn,
		otellog.SeverityError:     stdslog.LevelError,
		otellog.SeverityError4:    stdslog.LevelError,
		otellog.SeverityFatal:     stdslog.LevelError,
		otellog.SeverityFatal4:    stdslog.LevelError,
	}
	for severity, want := range cases {
		if got := severityToLevel(severity); got != want {
			t.Errorf("severityToLevel(%v) = %v, want %v", severity, got, want)
		}
	}
}
