package tool

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/samber/lo"
)

// CallMiddleware may refuse a call, or forward it unchanged once, before it
// returns. It runs for every call and must be safe for concurrent use. The
// decorated tool keeps its Effect, so a middleware must not add external
// effects.
type CallMiddleware func(next Caller) Caller

// Wrap decorates the calls of t. The first middleware is the outermost, and nil
// entries are skipped. The result unwraps to t, so [As] still finds what t
// declares. Without middlewares Wrap returns t itself.
func Wrap(t Tool, middlewares ...CallMiddleware) Tool {
	middlewares = slices.DeleteFunc(slices.Clone(middlewares), func(middleware CallMiddleware) bool { return middleware == nil })
	if len(middlewares) == 0 || lo.IsNil(t) {
		return t
	}
	return &wrappedTool{tool: t, middlewares: middlewares}
}

type wrappedTool struct {
	tool        Tool
	middlewares []CallMiddleware
}

func (w *wrappedTool) Definition() Definition { return w.tool.Definition() }

func (w *wrappedTool) Unwrap() Tool { return w.tool }

func (w *wrappedTool) Call(ctx context.Context, invocation Invocation) (Result, error) {
	return w.callFrom(ctx, invocation, 0)
}

func (w *wrappedTool) callFrom(ctx context.Context, invocation Invocation, index int) (result Result, err error) {
	if index == len(w.middlewares) {
		return w.tool.Call(ctx, invocation)
	}
	forward := &callContinuation{expected: invocation.admittedInput, next: w, index: index + 1}
	defer func() {
		if violation := forward.finish(result.InputRequest); violation != nil {
			result, err = Result{}, violation
		}
	}()
	next := w.middlewares[index](forward)
	if lo.IsNil(next) {
		return Result{}, fmt.Errorf("%w: middleware[%d] returned nil", ErrInvalidTool, index)
	}
	return next.Call(ctx, invocation)
}

type forwardPhase uint8

const (
	forwardPending forwardPhase = iota
	forwardRunning
	forwardClosed
	forwardViolated
)

var errInvalidForward = fmt.Errorf("%w: middleware must forward the admitted invocation at most once", ErrInvalidInvocation)

type callContinuation struct {
	mu       sync.Mutex
	expected *admittedInput
	next     *wrappedTool
	index    int
	phase    forwardPhase
	input    *InputRequest
}

func (c *callContinuation) Call(ctx context.Context, invocation Invocation) (Result, error) {
	c.mu.Lock()
	if c.phase != forwardPending || invocation.admittedInput != c.expected {
		c.phase = forwardViolated
		c.mu.Unlock()
		return Result{}, errInvalidForward
	}
	c.phase = forwardRunning
	next := c.next
	c.mu.Unlock()
	result, err := next.callFrom(ctx, invocation, c.index)
	c.mu.Lock()
	if c.phase == forwardRunning {
		c.phase = forwardClosed
		if err == nil && result.InputRequest != nil {
			c.input = new(*result.InputRequest)
		}
	}
	c.mu.Unlock()
	return result, err
}

func (c *callContinuation) finish(input *InputRequest) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	phase, requested := c.phase, c.input
	c.phase = forwardClosed
	c.next = nil
	c.expected = nil
	c.input = nil
	switch phase {
	case forwardViolated:
		return errInvalidForward
	case forwardRunning:
		return fmt.Errorf("%w: middleware returned before its forwarded call", ErrInvalidResult)
	}
	if input == nil {
		if requested != nil {
			return fmt.Errorf("%w: middleware cannot complete an input request", ErrInvalidResult)
		}
		return nil
	}
	if requested == nil || !requested.Equal(*input) {
		return fmt.Errorf("%w: middleware cannot originate or replace an input request", ErrInvalidResult)
	}
	return nil
}
