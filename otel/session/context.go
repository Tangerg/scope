package session

import (
	"context"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"github.com/Tangerg/scope/otel/errortelemetry"
	"github.com/Tangerg/scope/session"
)

type contextStore struct {
	middleware Middleware
	next       session.ContextStore
}

func (c contextStore) View(ctx context.Context, id session.ConversationID) (view session.ContextView, err error) {
	ctx, observation, err := c.middleware.start(ctx, operationView, id)
	if err != nil {
		return view, err
	}
	defer errortelemetry.Finish(&err, observation.finish)
	view, err = c.next.View(ctx, id)
	if err == nil {
		trace.SpanFromContext(ctx).SetAttributes(attribute.Int("session.active.message.count", len(view.Messages)), attribute.Bool("session.active.has_summary", view.Summary.Covered() != 0))
	}
	return view, err
}

func (c contextStore) Compact(ctx context.Context, id session.ConversationID, expected session.ViewRevision, summary session.Summary) (err error) {
	ctx, observation, err := c.middleware.start(ctx, operationCompact, id)
	if err != nil {
		return err
	}
	defer errortelemetry.Finish(&err, observation.finish)
	err = c.next.Compact(ctx, id, expected, summary)
	if err == nil {
		trace.SpanFromContext(ctx).SetAttributes(
			attribute.Int64("session.compaction.input.message.count", int64(expected.Head-expected.Covered)),
			attribute.Int64("session.compaction.retained.message.count", int64(expected.Head-summary.Covered())),
		)
	}
	return err
}

type rangeReader struct {
	middleware Middleware
	next       session.RangeReader
}

func (r rangeReader) ReadRange(ctx context.Context, id session.ConversationID, query session.Range) (page session.Page, err error) {
	ctx, observation, err := r.middleware.start(ctx, operationRange, id)
	if err != nil {
		return page, err
	}
	defer errortelemetry.Finish(&err, observation.finish)
	page, err = r.next.ReadRange(ctx, id, query)
	if err == nil {
		trace.SpanFromContext(ctx).SetAttributes(attribute.Int("session.range.message.count", len(page.Messages)))
	}
	return page, err
}

type RecallSearcher interface {
	Search(context.Context, session.RecallQuery) (session.RecallResult, error)
}

type recallSearcher struct {
	middleware Middleware
	next       RecallSearcher
}

func (r recallSearcher) Search(ctx context.Context, query session.RecallQuery) (result session.RecallResult, err error) {
	ctx, observation, err := r.middleware.start(ctx, operationRecall, "")
	if err != nil {
		return result, err
	}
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
