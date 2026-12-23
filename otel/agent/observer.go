package agent

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"sync"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/otel/internal/instrument"
)

const (
	instrumentationName               = "github.com/Tangerg/scope/otel/agent"
	durationUnit                      = "s"
	byteUnit                          = "By"
	processStartsMetricName           = "agent.process.starts"
	processExitsMetricName            = "agent.process.exits"
	invokeAgentDurationMetricName     = "gen_ai.invoke_agent.duration"
	processCommittedStepsMetricName   = "agent.process.committed_steps"
	processPreparedEffectsMetricName  = "agent.process.prepared_effects"
	processAcceptedMessagesMetricName = "agent.process.accepted_messages"
	effectDurationMetricName          = "agent.effect.duration"
	logOperationDurationMetricName    = "agent.log.operation.duration"
	logBatchBytesMetricName           = "agent.log.batch.bytes"
)

var (
	ErrInvalidConfig       = errors.New("otel/agent: invalid config")
	ErrObservationClosed   = errors.New("otel/agent: observer is closed")
	ErrObservationSequence = errors.New("otel/agent: noncontiguous log observation")
)

type ObserverConfig struct {
	TracerProvider trace.TracerProvider
	MeterProvider  metric.MeterProvider
}

// LogSource is what an [Observer] needs of a [run.Runtime].
type LogSource interface {
	Follow(ctx context.Context, root run.ProcessID, after run.LSN) iter.Seq2[run.Entry, error]
}

type Observer struct {
	tracer      trace.Tracer
	instruments observerInstruments
	mu          sync.Mutex
	closed      bool
	readers     map[*logProjection]context.CancelFunc
}

func NewObserver(config ObserverConfig) (*Observer, error) {
	instruments, err := newObserverInstruments(instrument.MeterProvider(config.MeterProvider).Meter(instrumentationName))
	if err != nil {
		return nil, err
	}
	return &Observer{tracer: instrument.TracerProvider(config.TracerProvider).Tracer(instrumentationName), instruments: instruments, readers: make(map[*logProjection]context.CancelFunc)}, nil
}

// Consume records the entries of the tree of root after the given position,
// whichever runtime writes them. It returns the position of the last entry that
// it recorded, even with an error, and the caller stores it to continue there
// later.
//
// When Consume returns, the spans that are still open end with the error.type
// agent.observation.incomplete. A later call records no span for a process or
// an effect that began before its position.
func (o *Observer) Consume(ctx context.Context, source LogSource, root run.ProcessID, after run.LSN) (run.LSN, error) {
	if o == nil || o.tracer == nil || lo.IsNil(source) || !root.IsRoot() {
		return after, ErrInvalidConfig
	}
	ctx, cancel := context.WithCancel(ctx)
	projection := newLogProjection(o, root)
	o.mu.Lock()
	if o.closed {
		o.mu.Unlock()
		cancel()
		return after, ErrObservationClosed
	}
	o.readers[projection] = cancel
	o.mu.Unlock()
	defer func() {
		cancel()
		projection.close()
		o.mu.Lock()
		delete(o.readers, projection)
		close(projection.done)
		o.mu.Unlock()
	}()
	for entry, err := range source.Follow(ctx, root, after) {
		if err != nil {
			return after, err
		}
		if entry.LSN == 0 || entry.LSN != after+1 {
			return after, ErrObservationSequence
		}
		if err := entry.ValidateFor(projection.root); err != nil {
			return after, err
		}
		if err := projection.apply(ctx, entry); err != nil {
			return after, err
		}
		after = entry.LSN
	}
	return after, nil
}

// Close ends every call of [Observer.Consume] and waits until they have
// returned or ctx is done.
func (o *Observer) Close(ctx context.Context) error {
	if o == nil || o.tracer == nil {
		return ErrInvalidConfig
	}
	o.mu.Lock()
	o.closed = true
	readers := make([]<-chan struct{}, 0, len(o.readers))
	for projection, cancel := range o.readers {
		cancel()
		readers = append(readers, projection.done)
	}
	o.mu.Unlock()
	for _, done := range readers {
		select {
		case <-done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

type observerInstruments struct {
	processStarts   metric.Int64Counter
	processExits    metric.Int64Counter
	processDuration metric.Float64Histogram
	steps           metric.Int64Counter
	effects         metric.Int64Counter
	messages        metric.Int64Counter
	effectDuration  metric.Float64Histogram
}

func newObserverInstruments(meter metric.Meter) (observerInstruments, error) {
	var instruments observerInstruments
	var failures []error
	counter := func(name string, target *metric.Int64Counter) {
		value, err := meter.Int64Counter(name)
		if err != nil {
			failures = append(failures, err)
		}
		*target = value
	}
	histogram := func(name string, target *metric.Float64Histogram) {
		value, err := meter.Float64Histogram(name, metric.WithUnit(durationUnit))
		if err != nil {
			failures = append(failures, err)
		}
		*target = value
	}
	counter(processStartsMetricName, &instruments.processStarts)
	counter(processExitsMetricName, &instruments.processExits)
	counter(processCommittedStepsMetricName, &instruments.steps)
	counter(processPreparedEffectsMetricName, &instruments.effects)
	counter(processAcceptedMessagesMetricName, &instruments.messages)
	histogram(invokeAgentDurationMetricName, &instruments.processDuration)
	histogram(effectDurationMetricName, &instruments.effectDuration)
	if len(failures) > 0 {
		return observerInstruments{}, fmt.Errorf("%w: %w", ErrInvalidConfig, errors.Join(failures...))
	}
	return instruments, nil
}
