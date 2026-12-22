package agent

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strconv"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	semconv "go.opentelemetry.io/otel/semconv/v1.41.0"
	"go.opentelemetry.io/otel/trace"

	"github.com/Tangerg/scope/agent/run"
)

const (
	processIDAttribute          attribute.Key = "agent.process.id"
	processRootIDAttribute      attribute.Key = "agent.process.root_id"
	processParentIDAttribute    attribute.Key = "agent.process.parent_id"
	processDepthAttribute       attribute.Key = "agent.process.depth"
	processStatusAttribute      attribute.Key = "agent.process.status"
	processCauseAttribute       attribute.Key = "agent.process.cause"
	programDigestAttribute      attribute.Key = "agent.program.digest"
	epochAttribute              attribute.Key = "agent.epoch"
	lsnAttribute                attribute.Key = "agent.log.lsn"
	effectIDAttribute           attribute.Key = "agent.effect.id"
	effectTargetAttribute       attribute.Key = "agent.effect.target"
	effectStatusAttribute       attribute.Key = "agent.effect.status"
	incompleteClassification                  = "agent.observation.incomplete"
	effectClassificationPrefix                = "agent.effect."
	processClassificationPrefix               = "agent."
)

type observedSpan struct {
	span       trace.Span
	at         time.Time
	attributes []attribute.KeyValue
}

// observedEffect keeps an Unknown Effect's span open, because a resolution or
// replay may still settle it. An exited process can no longer settle it, so
// the Exit ends the span with the recorded Unknown classification.
type observedEffect struct {
	observedSpan
	unknown string
}

type logProjection struct {
	observer  *Observer
	root      run.ProcessID
	processes map[run.ProcessID]observedSpan
	effects   map[run.EffectID]observedEffect
	done      chan struct{}
}

func newLogProjection(observer *Observer, root run.ProcessID) *logProjection {
	return &logProjection{observer: observer, root: root, processes: make(map[run.ProcessID]observedSpan), effects: make(map[run.EffectID]observedEffect), done: make(chan struct{})}
}

func (l *logProjection) apply(ctx context.Context, entry run.Entry) error {
	if start, ok := entry.Start(); ok {
		l.startProcess(ctx, entry, start)
	}
	switch fact := entry.Record.(type) {
	case run.ChildCanceled:
		l.settleEffect(ctx, entry, fact.EffectSettled())
	case run.Spawned:
		l.endEffect(ctx, entry, fact.EffectID(), run.SettlementStatusSucceeded, fact.At)
	case run.Stepped:
		for intent := range fact.Intents() {
			l.startEffect(ctx, entry, intent, fact.At)
		}
	case run.SignalAdmitted:
	case run.EffectSettled:
		l.settleEffect(ctx, entry, fact)
	case run.Exited:
		l.exitProcess(ctx, entry, fact)
	case run.ExecutionFailed:
		if process, present := l.processes[fact.Process]; present {
			process.span.AddEvent("agent.execution.failed", trace.WithTimestamp(fact.At), trace.WithAttributes(semconv.ErrorTypeKey.String(fact.Failure.Code())))
		}
	case run.Started, run.Activated, run.Checkpoint, run.ControlRequested:
	default:
		return run.ErrInvalidLog
	}
	l.recordUsage(ctx, entry.Record)
	return nil
}

func (l *logProjection) recordUsage(ctx context.Context, record run.Record) {
	_, usage := run.UsageFromRecord(record)
	if usage.CommittedSteps != 0 {
		l.observer.instruments.steps.Add(ctx, int64(usage.CommittedSteps))
	}
	if step, ok := record.(run.Stepped); ok {
		for intent := range step.Intents() {
			l.observer.instruments.effects.Add(ctx, 1, metric.WithAttributes(effectTargetAttribute.String(intent.Effect.Target().String())))
		}
	}
	if usage.AcceptedMessages != 0 {
		l.observer.instruments.messages.Add(ctx, int64(usage.AcceptedMessages))
	}
}

func (l *logProjection) startProcess(ctx context.Context, entry run.Entry, fact run.ProcessStart) {
	operation := semconv.GenAIOperationNameInvokeAgent
	attributes := []attribute.KeyValue{operation, semconv.GenAIAgentName(fact.Program.Name())}
	parentID, hasParent := fact.Process.Parent()
	if parent, ok := l.processes[parentID]; ok {
		ctx = trace.ContextWithSpan(ctx, parent.span)
	}
	spanAttributes := append([]attribute.KeyValue{}, attributes...)
	spanAttributes = append(spanAttributes, processIDAttribute.String(fact.Process.String()), processRootIDAttribute.String(l.root.String()), processDepthAttribute.Int(int(fact.Process.Depth())), programDigestAttribute.String(fact.Program.Digest().String()), uint64Attribute(epochAttribute, uint64(entry.Epoch)), uint64Attribute(lsnAttribute, uint64(entry.LSN)))
	if hasParent {
		spanAttributes = append(spanAttributes, processParentIDAttribute.String(parentID.String()))
	}
	_, span := l.observer.tracer.Start(ctx, operation.Value.AsString()+" "+fact.Program.Name(), trace.WithTimestamp(fact.At), trace.WithAttributes(spanAttributes...))
	l.processes[fact.Process] = observedSpan{span: span, at: fact.At, attributes: attributes}
	l.observer.instruments.processStarts.Add(ctx, 1, metric.WithAttributes(attributes...))
}

// startEffect opens the span of an Effect its Step declared at the instant the
// Step was committed.
func (l *logProjection) startEffect(ctx context.Context, entry run.Entry, intent run.EffectIntent, at time.Time) {
	if process, ok := l.processes[intent.ID.Process]; ok {
		ctx = trace.ContextWithSpan(ctx, process.span)
	}
	attributes := []attribute.KeyValue{effectTargetAttribute.String(intent.Effect.Target().String())}
	spanAttributes := append([]attribute.KeyValue{}, attributes...)
	spanAttributes = append(spanAttributes, effectIDAttribute.String(intent.ID.String()), processIDAttribute.String(intent.ID.Process.String()), uint64Attribute(epochAttribute, uint64(entry.Epoch)), uint64Attribute(lsnAttribute, uint64(entry.LSN)))
	_, span := l.observer.tracer.Start(ctx, "agent.effect", trace.WithTimestamp(at), trace.WithAttributes(spanAttributes...))
	l.effects[intent.ID] = observedEffect{observedSpan: observedSpan{span: span, at: at, attributes: attributes}}
}

func (l *logProjection) settleEffect(ctx context.Context, entry run.Entry, fact run.EffectSettled) {
	observed, open := l.effects[fact.ID]
	if open && fact.Outcome.Status() == run.SettlementStatusUnknown {
		attributes := []attribute.KeyValue{uint64Attribute(lsnAttribute, uint64(entry.LSN))}
		observed.unknown = effectClassificationPrefix + fact.Outcome.Status().String()
		if cause, interrupted := fact.Outcome.Interruption(); interrupted {
			observed.unknown = cause.Code()
			attributes = append(attributes, semconv.ErrorTypeKey.String(observed.unknown))
		}
		observed.span.AddEvent("agent.effect.unknown", trace.WithTimestamp(fact.At), trace.WithAttributes(attributes...))
		l.effects[fact.ID] = observed
		return
	}
	if failure, failed := fact.Outcome.Failure(); open && failed {
		classifySpan(observed.span, failure.Code())
	}
	l.endEffect(ctx, entry, fact.ID, fact.Outcome.Status(), fact.At)
}

// endEffect closes the span of an answered Effect. An observation that began
// after the Effect was declared has no span and marks its process instead.
func (l *logProjection) endEffect(ctx context.Context, entry run.Entry, id run.EffectID, status run.SettlementStatus, at time.Time) {
	observed, open := l.effects[id]
	if !open {
		if process, present := l.processes[id.Process]; present {
			process.span.AddEvent("agent.effect.settled", trace.WithTimestamp(at), trace.WithAttributes(effectIDAttribute.String(id.String()), effectStatusAttribute.String(status.String()), uint64Attribute(lsnAttribute, uint64(entry.LSN))))
		}
		return
	}
	attributes := append(slices.Clip(observed.attributes), effectStatusAttribute.String(status.String()))
	observed.span.SetAttributes(attributes...)
	if !at.Before(observed.at) {
		l.observer.instruments.effectDuration.Record(ctx, at.Sub(observed.at).Seconds(), metric.WithAttributes(attributes...))
	}
	observed.span.End(trace.WithTimestamp(at))
	delete(l.effects, id)
}

func (l *logProjection) exitProcess(ctx context.Context, entry run.Entry, fact run.Exited) {
	for id, observed := range l.effects {
		if id.Process != fact.Process {
			continue
		}
		observed.span.SetAttributes(append(slices.Clip(observed.attributes), effectStatusAttribute.String(run.SettlementStatusUnknown.String()))...)
		classifySpan(observed.span, observed.unknown)
		observed.span.End(trace.WithTimestamp(fact.At))
		delete(l.effects, id)
	}
	attributes := []attribute.KeyValue{processStatusAttribute.String(fact.Termination.Status().String()), processCauseAttribute.String(fact.Termination.Cause().String())}
	l.observer.instruments.processExits.Add(ctx, 1, metric.WithAttributes(attributes...))
	observed, ok := l.processes[fact.Process]
	if !ok {
		return
	}
	attributes = append(attributes, observed.attributes...)
	observed.span.SetAttributes(attributes...)
	observed.span.SetAttributes(uint64Attribute(lsnAttribute, uint64(entry.LSN)))
	if fact.Termination.Status() != run.StatusCompleted {
		classification := processClassificationPrefix + fact.Termination.Cause().String()
		if failure, failed := fact.Termination.Failure(); failed {
			classification = failure.Code()
		}
		classifySpan(observed.span, classification)
	}
	if !fact.At.Before(observed.at) {
		l.observer.instruments.processDuration.Record(ctx, fact.At.Sub(observed.at).Seconds(), metric.WithAttributes(attributes...))
	}
	observed.span.End(trace.WithTimestamp(fact.At))
	delete(l.processes, fact.Process)
}

func (l *logProjection) close() {
	for _, observed := range l.effects {
		classifySpan(observed.span, incompleteClassification)
		observed.span.End()
	}
	for _, observed := range l.processes {
		classifySpan(observed.span, incompleteClassification)
		observed.span.End()
	}
}

func classifySpan(span trace.Span, classification string) {
	span.SetStatus(codes.Error, classification)
	span.SetAttributes(semconv.ErrorTypeKey.String(classification))
	span.RecordError(fmt.Errorf("%s", classification))
}

func uint64Attribute(key attribute.Key, value uint64) attribute.KeyValue {
	if value > math.MaxInt64 {
		return key.String(strconv.FormatUint(value, 10))
	}
	return key.Int64(int64(value))
}
