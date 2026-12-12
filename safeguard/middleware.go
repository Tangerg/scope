package safeguard

import (
	"context"
	"errors"
	"fmt"
	"iter"

	"github.com/Tangerg/scope/core/invocation"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/core/chat"
)

// MiddlewareConfig controls one immutable Middleware. Matcher is required.
// OnBlock runs synchronously before a rejection is returned.
type MiddlewareConfig struct {
	Matcher Matcher
	Scope   Scope
	OnBlock func(context.Context, Block)
}

type Middleware struct {
	config MiddlewareConfig
}

func NewMiddleware(config MiddlewareConfig) (*Middleware, error) {
	if lo.IsNil(config.Matcher) {
		return nil, fmt.Errorf("%w: matcher is nil", ErrInvalidMiddlewareConfig)
	}
	if !config.Scope.Valid() {
		return nil, fmt.Errorf("%w: unknown scope %q", ErrInvalidMiddlewareConfig, config.Scope)
	}
	return &Middleware{config: config}, nil
}

func (m *Middleware) decision(ctx context.Context, direction Direction, match Match, err error) error {
	if err != nil {
		return fmt.Errorf("safeguard: match %s content: %w", direction, err)
	}
	if !match.Found {
		return nil
	}
	block := Block{Direction: direction, Term: match.Term}
	if m.config.OnBlock != nil {
		m.config.OnBlock(ctx, block)
	}
	return &UnsafeError{Block: block}
}

type observedWork uint8

const (
	noExternalWork observedWork = iota
	inputScreened
	modelOutput
)

// A declined generation after an external check is a failed composite call.
// Once the model produced output, a claim of non-execution is contradictory.
func (o observedWork) failure(err error) error {
	if err == nil || o == noExternalWork || invocation.ClassifyFailure(err) != invocation.FailureNotExecuted {
		return err
	}
	kind := invocation.FailureFailed
	if o == modelOutput {
		kind = invocation.FailureUnknown
	}
	return &invocation.Failure{Kind: kind, Cause: err}
}

func (m *Middleware) screenInput(ctx context.Context, request *chat.Request) (observedWork, error) {
	if !m.config.Scope.inspects(DirectionInput) {
		return noExternalWork, nil
	}
	if err := ctx.Err(); err != nil {
		return noExternalWork, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	if err := request.Validate(); err != nil {
		return noExternalWork, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
	}
	// Only the built-in substring check guarantees that a successful match
	// stayed local. An arbitrary Matcher may have called a policy service.
	_, local := m.config.Matcher.(*SubstringMatcher)
	work := noExternalWork
	for index := range request.Messages {
		message := &request.Messages[index]
		if message.Role != chat.RoleSystem && message.Role != chat.RoleUser {
			continue
		}
		text := message.Text()
		if text == "" {
			continue
		}
		match, matchErr := m.config.Matcher.Match(ctx, text)
		if err := m.decision(ctx, DirectionInput, match, matchErr); err != nil {
			kind := invocation.ClassifyFailure(matchErr)
			switch {
			case local:
				kind = invocation.FailureNotExecuted
			case matchErr == nil:
				kind = invocation.FailureFailed
			}
			return work, work.failure(&invocation.Failure{Kind: kind, Cause: err})
		}
		if !local {
			work = inputScreened
		}
	}
	return work, nil
}

func (m *Middleware) screenOutput(ctx context.Context, response *chat.Response) error {
	if response == nil || !m.config.Scope.inspects(DirectionOutput) {
		return nil
	}
	text := response.Output.Text()
	if text == "" {
		return nil
	}
	match, err := m.config.Matcher.Match(ctx, text)
	return m.decision(ctx, DirectionOutput, match, err)
}

// Call is a [chat.CallMiddleware]. Input is screened before the model runs;
// output is screened before a response becomes visible to the caller.
func (m *Middleware) Call(next chat.Model) chat.Model {
	return chat.ModelFunc(func(ctx context.Context, request *chat.Request) (*chat.Response, error) {
		work, err := m.screenInput(ctx, request)
		if err != nil {
			return nil, err
		}

		response, err := next.Call(ctx, request)
		if screeningErr := m.screenOutput(ctx, response); screeningErr != nil {
			return nil, m.outputFailure(err, screeningErr)
		}
		if response != nil {
			work = modelOutput
		}
		return response, work.failure(err)
	})
}

func (m *Middleware) outputFailure(cause, screeningErr error) error {
	kind := invocation.FailureFailed
	if cause != nil && invocation.ClassifyFailure(cause) != invocation.FailureFailed {
		kind = invocation.FailureUnknown
	}
	return &invocation.Failure{Kind: kind, Cause: errors.Join(cause, screeningErr)}
}

// Stream is a [chat.StreamMiddleware]. Incremental matchers screen both the
// delivered fragments and the assembled text before yielding each chunk.
// Other matchers screen the complete buffered output once. A safe, completed
// generation survives a later provider error. A chunk paired with an error is
// never exposed.
func (m *Middleware) Stream(next chat.Streamer) chat.Streamer {
	return chat.StreamerFunc(func(ctx context.Context, request *chat.Request) iter.Seq2[*chat.ResponseDelta, error] {
		return func(yield func(*chat.ResponseDelta, error) bool) {
			work, err := m.screenInput(ctx, request)
			if err != nil {
				yield(nil, err)
				return
			}
			deliver := func(delta *chat.ResponseDelta, err error) bool {
				if err != nil {
					yield(nil, work.failure(err))
					return false
				}
				if delta != nil {
					work = modelOutput
				}
				return yield(delta, nil)
			}
			output := m.config.Scope.inspects(DirectionOutput)
			var scan *outputScan
			if matcher, ok := m.config.Matcher.(StreamMatcher); ok && output {
				fragments, scanErr := startScan(matcher)
				if scanErr != nil {
					deliver(nil, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: scanErr})
					return
				}
				scan = &outputScan{matcher: matcher, fragments: fragments, opened: make(map[int]struct{})}
			}
			sequence := next.Stream(ctx, request)
			switch {
			case sequence == nil:
				deliver(nil, chat.ErrNilStream)
			case !output:
				sequence(deliver)
			case scan != nil:
				m.incremental(ctx, sequence, scan, deliver)
			default:
				m.buffered(ctx, sequence, deliver)
			}
		}
	})
}

func (m *Middleware) incremental(ctx context.Context, sequence iter.Seq2[*chat.ResponseDelta, error], scan *outputScan, yield func(*chat.ResponseDelta, error) bool) {
	var response chat.ResponseAccumulator
	for delta, err := range sequence {
		if err != nil {
			yield(nil, err)
			return
		}
		if err := response.Add(delta); err != nil {
			yield(nil, err)
			return
		}
		match, err := scan.screen(ctx, delta, &response)
		if failure := m.decision(ctx, DirectionOutput, match, err); failure != nil {
			yield(nil, m.outputFailure(nil, failure))
			return
		}
		if !yield(delta, nil) {
			return
		}
	}
	if _, err := response.Response(); err != nil {
		yield(nil, err)
	}
}

func (m *Middleware) buffered(ctx context.Context, sequence iter.Seq2[*chat.ResponseDelta, error], yield func(*chat.ResponseDelta, error) bool) {
	var buffer []*chat.ResponseDelta
	// Collect owns completion and failure evidence, including provider errors
	// after a finish reason. Only deltas it accepted belong to the replay.
	response, err := chat.Collect(func(admit func(*chat.ResponseDelta, error) bool) {
		for delta, streamErr := range sequence {
			if !admit(delta, streamErr) {
				return
			}
			buffer = append(buffer, delta.Clone())
		}
	})
	if response != nil {
		if failure := m.screenOutput(ctx, response); failure != nil {
			yield(nil, m.outputFailure(err, failure))
			return
		}
		for _, delta := range buffer {
			if !yield(delta, nil) {
				return
			}
		}
	}
	if err != nil {
		yield(nil, err)
	}
}

// The fragment scan also covers the message until text is inserted before an
// earlier fragment. Only the accumulator knows how to render that new prefix.
type outputScan struct {
	matcher   StreamMatcher
	fragments Scan
	message   Scan
	opened    map[int]struct{}
	last      int
}

func startScan(matcher StreamMatcher) (Scan, error) {
	scan := matcher.NewScan()
	if lo.IsNil(scan) {
		return nil, fmt.Errorf("%w: matcher returned a nil scan", ErrInvalidMiddlewareConfig)
	}
	return scan, nil
}

func (o *outputScan) screen(ctx context.Context, delta *chat.ResponseDelta, response *chat.ResponseAccumulator) (Match, error) {
	text := delta.Text()
	result, err := o.fragments.Add(ctx, text)
	if err != nil || result.Found {
		return result, err
	}

	inserted := false
	for i := range delta.Parts {
		part := &delta.Parts[i]
		// Citations can open a text part before its first visible bytes.
		if part.Kind != chat.PartDeltaText && part.Kind != chat.PartDeltaCitation {
			continue
		}
		if _, ok := o.opened[part.Index]; !ok {
			o.opened[part.Index] = struct{}{}
			o.last = part.Index
		} else if part.Kind == chat.PartDeltaText && part.Index != o.last {
			inserted = true
		}
	}
	if inserted {
		o.message, err = startScan(o.matcher)
		if err != nil {
			return Match{}, err
		}
		return o.message.Add(ctx, response.Text())
	}
	if o.message != nil && text != "" {
		return o.message.Add(ctx, text)
	}
	return result, nil
}
