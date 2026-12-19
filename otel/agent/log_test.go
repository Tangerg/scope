package agent_test

import (
	"context"
	jsonv2 "encoding/json/v2"
	"errors"
	"iter"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/jsonschema"
	agentotel "github.com/Tangerg/scope/otel/agent"
)

type observerHarness struct {
	observer   *agentotel.Observer
	middleware agentotel.Middleware
	spans      *tracetest.SpanRecorder
	metrics    *sdkmetric.ManualReader
}

func newObserverHarness(t testing.TB) observerHarness {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	tracer := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans), sdktrace.WithSampler(sdktrace.AlwaysSample()))
	reader := sdkmetric.NewManualReader()
	meter := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	observer, err := agentotel.NewObserver(agentotel.ObserverConfig{TracerProvider: tracer, MeterProvider: meter})
	if err != nil {
		t.Fatal(err)
	}
	middleware, err := agentotel.NewMiddleware(agentotel.MiddlewareConfig{TracerProvider: tracer, MeterProvider: meter})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, close := range []func(context.Context) error{observer.Close, meter.Shutdown, tracer.Shutdown} {
			if err := close(context.Background()); err != nil {
				t.Error(err)
			}
		}
	})
	return observerHarness{observer: observer, middleware: middleware, spans: spans, metrics: reader}
}

type testDefinition struct{ descriptor run.Descriptor }

func (t testDefinition) Descriptor() run.Descriptor               { return t.descriptor }
func (t testDefinition) Start(run.Payload) (run.Execution, error) { return &testExecution{}, nil }

func (t testDefinition) Restore(_ context.Context, state run.ExecutionState) (run.Execution, error) {
	value, err := state.Decode[testExecution](t.descriptor.Name())
	return &value, err
}

type testExecution struct {
	Called bool `json:"called"`
}

func (t *testExecution) Snapshot() (run.ExecutionState, error) {
	return run.NewExecutionState("test.otel", t)
}

func (t *testExecution) Step(_ context.Context, turn run.Turn) (run.Transition, error) {
	if !t.Called {
		t.Called = true
		prompt, err := run.EncodePayload(map[string]string{"private": "secret-prompt"})
		if err != nil {
			return run.Transition{}, err
		}
		effect, err := run.NewDispatcherEffect(prompt, run.EffectPolicy{Replay: run.ReplayPolicyNever})
		if err != nil {
			return run.Transition{}, err
		}
		return run.Yield(0, []run.Effect{effect})
	}
	if turn.Messages.Len() != 1 {
		return run.Transition{}, run.ErrInvalidMessage
	}
	completion, ok := turn.Messages.At(0).(run.Completion)
	if !ok {
		return run.Transition{}, run.ErrInvalidMessage
	}
	payload := completion.Outcome.Payload()
	return run.Complete(1, payload)
}

type testDispatcher struct{ err error }

func (t testDispatcher) Dispatch(context.Context, run.EffectRequest, run.DeltaEmitter) (run.Settlement, error) {
	if t.err != nil {
		return run.Settlement{}, t.err
	}
	result, err := run.EncodePayload("secret-result")
	if err != nil {
		return run.Settlement{}, err
	}
	return run.NewSettlement(run.SettlementStatusSucceeded, result)
}

func startObservedExecution(t *testing.T, h observerHarness, next run.Dispatcher) (*run.Handle[string], *run.MemoryStore) {
	t.Helper()
	store := run.NewMemoryStore()
	runtime, err := run.New(t.Context(), run.Config{
		Build: "otel-test", Store: h.middleware.Store(store),
		DispatchMiddlewares: []run.DispatchMiddleware{h.middleware.Dispatch},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := runtime.Close(context.Background()); closeErr != nil {
			t.Error(closeErr)
		}
	})
	schema, err := jsonschema.For[string]()
	if err != nil {
		t.Fatal(err)
	}
	descriptor, err := run.NewDescriptor(run.DescriptorConfig{Name: "test.otel", Description: "Record durable work", InputSchema: schema, OutputSchema: schema})
	if err != nil {
		t.Fatal(err)
	}
	program, err := run.Bind[string, string](runtime.Compiler(), run.BindingConfig{Definition: testDefinition{descriptor}, Dispatcher: next, Revision: "test"})
	if err != nil {
		t.Fatal(err)
	}
	handle, err := runtime.Start(t.Context(), program, run.StartRequest[string]{ID: run.StartID{Scope: "otel", Key: t.Name()}, Input: "secret-input"})
	if err != nil {
		t.Fatal(err)
	}
	return handle, store
}

func observedExecution(t *testing.T, h observerHarness) (*run.Handle[string], *run.MemoryStore) {
	handle, store := startObservedExecution(t, h, testDispatcher{})
	if _, err := handle.Await(t.Context()); err != nil {
		t.Fatal(err)
	}
	result, err := handle.Await(t.Context())
	if err != nil || result.Termination().Status() != run.StatusCompleted {
		t.Fatal(result, err)
	}
	return handle, store
}

func TestCommittedLogProjectsDurableLifecycleAndRedactsPayloads(t *testing.T) {
	h := newObserverHarness(t)
	handle, store := observedExecution(t, h)
	cursor, err := h.observer.Consume(t.Context(), handle, 0)
	if err != nil {
		t.Fatal(err)
	}
	log, ok, err := store.Load(t.Context(), handle.ID())
	if err != nil || !ok || cursor != log.Head() {
		t.Fatal(cursor, log.Head(), ok, err)
	}
	var process, effect sdktrace.ReadOnlySpan
	for _, span := range h.spans.Ended() {
		switch span.Name() {
		case "invoke_agent test.otel":
			process = span
		case "agent.effect":
			effect = span
		}
		encoded, err := jsonv2.Marshal(struct {
			Attributes []attribute.KeyValue
			Events     []sdktrace.Event
			Status     sdktrace.Status
		}{span.Attributes(), span.Events(), span.Status()})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "secret-") {
			t.Fatalf("sensitive payload reached telemetry: %s", encoded)
		}
	}
	if process == nil || effect == nil || effect.Parent().SpanID() != process.SpanContext().SpanID() {
		t.Fatalf("missing process/effect hierarchy: process=%v effect=%v spans=%v", process, effect, h.spans.Ended())
	}
	if process.Status().Code == codes.Error || effect.Status().Code == codes.Error {
		t.Fatal("successful committed work reported failure")
	}
	var metrics metricdata.ResourceMetrics
	if err := h.metrics.Collect(t.Context(), &metrics); err != nil {
		t.Fatal(err)
	}
	counts := map[string]int64{}
	for _, scope := range metrics.ScopeMetrics {
		for _, measurement := range scope.Metrics {
			if sum, ok := measurement.Data.(metricdata.Sum[int64]); ok {
				for _, point := range sum.DataPoints {
					counts[measurement.Name] += point.Value
					for _, value := range point.Attributes.ToSlice() {
						if strings.Contains(string(value.Key), ".id") || value.Key == "agent.epoch" || value.Key == "agent.log.lsn" {
							t.Errorf("identity metric label %s", value.Key)
						}
					}
				}
			}
		}
	}
	for name, want := range map[string]int64{"agent.process.starts": 1, "agent.process.exits": 1, "agent.process.committed_steps": 2, "agent.process.prepared_effects": 1} {
		if counts[name] != want {
			t.Errorf("%s=%d,want %d", name, counts[name], want)
		}
	}
}

type recordedSource struct {
	root    run.ProcessID
	entries []run.Entry
}

func (r recordedSource) ID() run.ProcessID { return r.root }

func (r recordedSource) Observe(_ context.Context, after run.LSN) iter.Seq2[run.Entry, error] {
	return func(yield func(run.Entry, error) bool) {
		for _, entry := range r.entries {
			if entry.LSN > after && !yield(entry, nil) {
				return
			}
		}
	}
}

func TestObservationCursorResumesWithoutRepeatingRecords(t *testing.T) {
	h := newObserverHarness(t)
	handle, store := observedExecution(t, h)
	log, _, err := store.Load(t.Context(), handle.ID())
	if err != nil {
		t.Fatal(err)
	}
	var cut int
	for index, entry := range log.Entries {
		if step, ok := entry.Record.(run.Stepped); ok && step.Transition.EffectCount() != 0 {
			cut = index + 1
			break
		}
	}
	if cut == 0 {
		t.Fatal("no Step declared an Effect")
	}
	after, err := h.observer.Consume(t.Context(), recordedSource{log.Root, log.Entries[:cut]}, 0)
	if err != nil {
		t.Fatal(err)
	}
	firstSpans := len(h.spans.Ended())
	resumed, err := h.observer.Consume(t.Context(), recordedSource{log.Root, log.Entries}, after)
	if err != nil || resumed != log.Head() {
		t.Fatal(resumed, err)
	}
	if len(h.spans.Ended()) != firstSpans {
		t.Fatal("resume fabricated a historical start or duration")
	}
}

func TestObservationRejectsNoncontiguousPositions(t *testing.T) {
	h := newObserverHarness(t)
	root, _ := run.ParseProcessID("root")
	cursor, err := h.observer.Consume(t.Context(), recordedSource{root, []run.Entry{{LSN: 2, Epoch: 1, Record: run.Activated{}}}}, 0)
	if cursor != 0 || !errors.Is(err, agentotel.ErrObservationSequence) {
		t.Fatal(cursor, err)
	}
}

type blockedSource struct {
	root    run.ProcessID
	entered chan struct{}
}

func (b blockedSource) ID() run.ProcessID { return b.root }

func (b blockedSource) Observe(ctx context.Context, _ run.LSN) iter.Seq2[run.Entry, error] {
	return func(yield func(run.Entry, error) bool) { close(b.entered); <-ctx.Done(); yield(run.Entry{}, ctx.Err()) }
}

func TestCloseCancelsAndJoinsReaders(t *testing.T) {
	h := newObserverHarness(t)
	root, _ := run.ParseProcessID("root")
	source := blockedSource{root, make(chan struct{})}
	done := make(chan error, 1)
	go func() { _, err := h.observer.Consume(t.Context(), source, 0); done <- err }()
	<-source.entered
	if err := h.observer.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := h.observer.Consume(t.Context(), recordedSource{root: root}, 0); !errors.Is(err, agentotel.ErrObservationClosed) {
		t.Fatal(err)
	}
}

type rejectedStore struct {
	cause                 error
	appends, loads, reads int
}

func (r *rejectedStore) Append(context.Context, run.Batch) error { r.appends++; return r.cause }

func (r *rejectedStore) Load(context.Context, run.ProcessID) (run.Log, bool, error) {
	r.loads++
	return run.Log{}, false, r.cause
}

func (r *rejectedStore) Read(context.Context, run.ProcessID, run.LSN) iter.Seq2[run.Entry, error] {
	return func(yield func(run.Entry, error) bool) {
		r.reads++
		yield(run.Entry{}, r.cause)
	}
}

func TestStoreDecorationPreservesErrorsAndDoesNotLeakDiagnostics(t *testing.T) {
	for _, cause := range []error{run.ErrEpochConflict, run.ErrCommitConflict, errors.New("secret-database-diagnostic")} {
		t.Run(cause.Error(), func(t *testing.T) {
			h := newObserverHarness(t)
			next := &rejectedStore{cause: cause}
			store := h.middleware.Store(next)
			root, _ := run.ParseProcessID("root")
			if err := store.Append(t.Context(), observedBatch(t, root)); !errors.Is(err, cause) {
				t.Fatal(err)
			}
			if _, found, err := store.Load(t.Context(), root); !errors.Is(err, cause) || found {
				t.Fatal(found, err)
			}
			for _, err := range store.Read(t.Context(), root, 0) {
				if !errors.Is(err, cause) {
					t.Fatal(err)
				}
			}
			if next.appends != 1 || next.loads != 1 || next.reads != 1 {
				t.Fatal("decoration changed call count")
			}
			for _, span := range h.spans.Ended() {
				if strings.Contains(span.Status().Description, "secret-") {
					t.Fatal("diagnostic leaked")
				}
				for _, event := range span.Events() {
					for _, value := range event.Attributes {
						if strings.Contains(value.Value.AsString(), "secret-") {
							t.Fatal("diagnostic leaked")
						}
					}
				}
			}
		})
	}
}

func TestMiddlewareDecoratesNothingWithoutAValueAndFailsUnconstructed(t *testing.T) {
	h := newObserverHarness(t)
	for _, next := range []run.Store{nil, (*run.MemoryStore)(nil)} {
		if store := h.middleware.Store(next); store != nil {
			t.Fatalf("Store(%T) = %T, want nil", next, store)
		}
	}
	for _, next := range []run.Dispatcher{nil, (*testDispatcher)(nil)} {
		if dispatcher := h.middleware.Dispatch(next); dispatcher != nil {
			t.Fatalf("Dispatch(%T) = %T, want nil", next, dispatcher)
		}
	}
	var zero agentotel.Middleware
	next := &rejectedStore{}
	store := zero.Store(next)
	root, _ := run.ParseProcessID("root")
	if err := store.Append(t.Context(), observedBatch(t, root)); !errors.Is(err, agentotel.ErrInvalidConfig) {
		t.Fatalf("Append = %v", err)
	}
	if _, found, err := store.Load(t.Context(), root); !errors.Is(err, agentotel.ErrInvalidConfig) || found {
		t.Fatalf("Load = %v, %v", found, err)
	}
	for _, err := range store.Read(t.Context(), root, 0) {
		if !errors.Is(err, agentotel.ErrInvalidConfig) {
			t.Fatalf("Read = %v", err)
		}
	}
	if next.appends != 0 || next.loads != 0 || next.reads != 0 {
		t.Fatal("an unconstructed Middleware passed calls through uninstrumented")
	}
	if _, err := zero.Dispatch(testDispatcher{}).Dispatch(t.Context(), run.EffectRequest{}, nil); !errors.Is(err, agentotel.ErrInvalidConfig) {
		t.Fatalf("Dispatch = %v", err)
	}
}

func observedBatch(t testing.TB, root run.ProcessID) run.Batch {
	t.Helper()
	batch, err := run.NewBatch(root, 1, 2, run.ControlRequested{Origin: run.ControlOriginHost, Process: root, Kind: run.ControlPause, Reason: "pause", At: time.Unix(1, 0)})
	if err != nil {
		t.Fatal(err)
	}
	return batch
}

func TestBatchMetricMeasuresEncodedRecordBodies(t *testing.T) {
	h := newObserverHarness(t)
	root, err := run.ParseProcessID("root")
	if err != nil {
		t.Fatal(err)
	}
	batch := observedBatch(t, root)
	store := h.middleware.Store(&rejectedStore{})
	if err := store.Append(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	var metrics metricdata.ResourceMetrics
	if err := h.metrics.Collect(t.Context(), &metrics); err != nil {
		t.Fatal(err)
	}
	for _, scope := range metrics.ScopeMetrics {
		for _, metric := range scope.Metrics {
			if metric.Name != "agent.log.batch.bytes" {
				continue
			}
			points := metric.Data.(metricdata.Histogram[int64]).DataPoints
			if len(points) != 1 || points[0].Count != 1 || points[0].Sum != int64(len(batch.EncodedEntries()[0].Body)) {
				t.Fatalf("record body histogram: %+v", points)
			}
			return
		}
	}
	t.Fatal("missing record body histogram")
}

func BenchmarkLogObservation(b *testing.B) {
	h := newObserverHarness(b)
	root, _ := run.ParseProcessID("root")
	batch := observedBatch(b, root)
	store := h.middleware.Store(&rejectedStore{})
	b.ReportAllocs()
	for b.Loop() {
		if err := store.Append(b.Context(), batch); err != nil {
			b.Fatal(err)
		}
	}
}
