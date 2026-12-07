package session

import (
	"context"

	"github.com/samber/lo"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/Tangerg/scope/otel/errortelemetry"
	coresession "github.com/Tangerg/scope/session"
)

func (m Middleware) Context(next coresession.ContextStore) coresession.ContextStore {
	if lo.IsNil(next) {
		return nil
	}
	return contextStore{middleware: m, next: next}
}

type contextStore struct {
	middleware Middleware
	next       coresession.ContextStore
}

func (c contextStore) View(ctx context.Context, id coresession.ConversationID) (view coresession.ContextView, err error) {
	if validationErr := c.middleware.validate(); validationErr != nil {
		return view, validationErr
	}
	ctx, observation := c.middleware.start(ctx, operationView, id)
	defer errortelemetry.Finish(&err, observation.finish)
	view, err = c.next.View(ctx, id)
	if err == nil {
		trace.SpanFromContext(ctx).SetAttributes(attribute.Int("session.active.message.count", len(view.Messages)), attribute.Bool("session.active.has_summary", view.Summary != ""))
	}
	return view, err
}

func (c contextStore) Compact(ctx context.Context, id coresession.ConversationID, compaction coresession.Compaction) (err error) {
	if validationErr := c.middleware.validate(); validationErr != nil {
		return validationErr
	}
	ctx, observation := c.middleware.start(ctx, operationCompact, id)
	defer errortelemetry.Finish(&err, observation.finish)
	err = c.next.Compact(ctx, id, compaction)
	if err == nil && compaction.Expected.Head >= compaction.Covered && compaction.Covered >= compaction.Expected.Covered {
		trace.SpanFromContext(ctx).SetAttributes(
			attribute.Int64("session.compaction.input.message.count", int64(compaction.Expected.Head-compaction.Expected.Covered)),
			attribute.Int64("session.compaction.retained.message.count", int64(compaction.Expected.Head-compaction.Covered)),
		)
	}
	return err
}

func (m Middleware) Range(next coresession.RangeReader) coresession.RangeReader {
	if lo.IsNil(next) {
		return nil
	}
	return rangeReader{middleware: m, next: next}
}

type rangeReader struct {
	middleware Middleware
	next       coresession.RangeReader
}

func (r rangeReader) ReadRange(ctx context.Context, id coresession.ConversationID, query coresession.Range) (page coresession.Page, err error) {
	if validationErr := r.middleware.validate(); validationErr != nil {
		return page, validationErr
	}
	ctx, observation := r.middleware.start(ctx, operationRange, id)
	defer errortelemetry.Finish(&err, observation.finish)
	page, err = r.next.ReadRange(ctx, id, query)
	if err == nil {
		trace.SpanFromContext(ctx).SetAttributes(attribute.Int("session.range.message.count", len(page.Messages)))
	}
	return page, err
}

type RecallSearcher interface {
	Search(context.Context, coresession.RecallQuery) (coresession.RecallResult, error)
}

func (m Middleware) Recall(next RecallSearcher) RecallSearcher {
	if lo.IsNil(next) {
		return nil
	}
	return recallSearcher{middleware: m, next: next}
}

type recallSearcher struct {
	middleware Middleware
	next       RecallSearcher
}

func (r recallSearcher) Search(ctx context.Context, query coresession.RecallQuery) (result coresession.RecallResult, err error) {
	if validationErr := r.middleware.validate(); validationErr != nil {
		return result, validationErr
	}
	ctx, observation := r.middleware.start(ctx, operationRecall, "")
	defer errortelemetry.Finish(&err, observation.finish)
	result, err = r.next.Search(ctx, query)
	if err == nil {
		size := 0
		for _, match := range result.Matches {
			size += len(match.Excerpt)
		}
		trace.SpanFromContext(ctx).SetAttributes(attribute.Int("session.recall.match.count", len(result.Matches)), attribute.Int("session.recall.excerpt.bytes", size))
	}
	return result, err
}
