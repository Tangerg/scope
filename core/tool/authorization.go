package tool

import (
	"context"
	"errors"
	"fmt"

	"github.com/samber/lo"
)

// Authorization describes the call that waits for a decision: the tool's
// definition and its validated arguments.
type Authorization struct {
	*admittedInput
}

// Authorizer decides whether a call may run: true permits it and false refuses
// it. An error means that no decision was possible, and the call does not run.
type Authorizer interface {
	Authorize(ctx context.Context, authorization Authorization) (bool, error)
}

type AuthorizerFunc func(context.Context, Authorization) (bool, error)

func (a AuthorizerFunc) Authorize(ctx context.Context, authorization Authorization) (bool, error) {
	return a(ctx, authorization)
}

type GuardConfig struct {
	Authorizer Authorizer
}

// Guard asks an [Authorizer] before every call; Call is a [CallMiddleware]. A
// refused call returns a [Failure] of FailureKindRejected.
type Guard struct{ authorizer Authorizer }

func NewGuard(config GuardConfig) (Guard, error) {
	if lo.IsNil(config.Authorizer) {
		return Guard{}, fmt.Errorf("%w: authorizer is nil", ErrInvalidTool)
	}
	return Guard{authorizer: config.Authorizer}, nil
}

func (g Guard) Call(next Caller) Caller {
	return CallerFunc(func(ctx context.Context, invocation Invocation) (Result, error) {
		if lo.IsNil(g.authorizer) || lo.IsNil(next) {
			return Result{}, fmt.Errorf("%w: authorization middleware is unconfigured", ErrInvalidTool)
		}
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		name := invocation.Definition().Name
		allowed, err := g.authorizer.Authorize(ctx, Authorization{admittedInput: invocation.admittedInput})
		if err != nil {
			return Result{}, errors.Join(ctx.Err(), &AuthorizationError{name: name, cause: err})
		}
		if err := ctx.Err(); err != nil {
			return Result{}, err
		}
		if !allowed {
			failure, err := NewFailure(FailureConfig{Kind: FailureKindRejected, Output: NewTextOutput(fmt.Sprintf("tool %q is not authorized", name))})
			if err != nil {
				return Result{}, err
			}
			return Result{}, failure
		}
		return next.Call(ctx, invocation)
	})
}
