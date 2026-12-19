package tool

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/samber/lo"
)

// CallMiddleware may reject or synchronously forward an invocation once.
// A substitution attempt consumes the forward. Middleware must preserve
// invocation identity and cannot manufacture a continuation. A
// middleware that adds business effects needs a new Tool contract; transparent
// composition cannot inherit replay guarantees for additional external work.
// Wrap invokes the factory for each call, so it must be concurrency-safe and
// leave the lifetime of shared resources with its constructor or host.
type CallMiddleware func(next Caller) Caller

// Wrap decorates the calls of t. The first middleware is outermost and nil
// entries are skipped, as in chat.Wrap. The result unwraps to t, so every
// declaration t makes stays discoverable through As; with no middleware, or a
// nil t, Wrap returns t itself.
func Wrap(t Tool, middlewares ...CallMiddleware) Tool {
	middlewares = slices.DeleteFunc(slices.Clone(middlewares), func(middleware CallMiddleware) bool { return middleware == nil })
	if len(middlewares) == 0 || lo.IsNil(t) {
		return t
	}
	return &wrappedTool{tool: t, middlewares: middlewares}
}

// wrappedTool forwards Definition to the Tool it decorates rather than caching
// it: Bind reads the definition once, and a second copy could disagree.
type wrappedTool struct {
	tool        Tool
	middlewares []CallMiddleware
}

func (w *wrappedTool) Definition() Definition { return w.tool.Definition() }

func (w *wrappedTool) Unwrap() Tool { return w.tool }

func (w *wrappedTool) Call(ctx context.Context, invocation Invocation) (Result, error) {
	return w.callFrom(ctx, invocation, 0)
}

// callFrom gives each middleware a forward valid for this call alone, so a
// middleware can neither repeat nor outlive the execution it was admitted for.
func (w *wrappedTool) callFrom(ctx context.Context, invocation Invocation, index int) (result Result, err error) {
	if index == len(w.middlewares) {
		return w.tool.Call(ctx, invocation)
	}
	forward := &callContinuation{expected: invocation.admittedInput, next: w, index: index + 1}
	// A panic in either the factory or the middleware must revoke forwarding.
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
	// A late completion cannot undo a violation or reopen a closed call.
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
