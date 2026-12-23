package safeguard

import (
	"context"
	"errors"
	"fmt"
)

var (
	ErrUnsafeContent           = errors.New("safeguard: unsafe content")
	ErrInvalidMiddlewareConfig = errors.New("safeguard: invalid middleware config")
	ErrInvalidSubstringConfig  = errors.New("safeguard: invalid substring matcher config")
)

// Scope selects what a [Middleware] screens. The zero value is [ScopeBoth].
type Scope string

const (
	ScopeBoth Scope = ""
	// ScopeInput screens the system and user messages of a request.
	ScopeInput Scope = Scope(DirectionInput)
	// ScopeOutput screens the text of a response.
	ScopeOutput Scope = Scope(DirectionOutput)
)

func (s Scope) Valid() bool {
	switch s {
	case ScopeInput, ScopeOutput, ScopeBoth:
		return true
	default:
		return false
	}
}

func (s Scope) inspects(direction Direction) bool {
	return direction.Valid() && (s == ScopeBoth || s == Scope(direction))
}

type Direction string

const (
	DirectionInput  Direction = "input"
	DirectionOutput Direction = "output"
)

func (d Direction) Valid() bool {
	return d == DirectionInput || d == DirectionOutput
}

// Match is the result of a [Matcher]. Term becomes part of the [UnsafeError],
// so leave it empty to keep it secret.
type Match struct {
	Term  string
	Found bool
}

// Matcher decides whether a text is unsafe.
type Matcher interface {
	// Match returns an error if it reaches no decision, which also fails the
	// call.
	Match(ctx context.Context, text string) (Match, error)
}

// StreamMatcher is implemented by a [Matcher] that can screen a text as it
// arrives. One stream may use several Scans, which must not share state.
type StreamMatcher interface {
	NewScan() Scan
}

// Scan screens the fragments of one text in order and finds a match that spans
// fragments. An error means that it reached no decision. One goroutine uses it
// at a time.
type Scan interface {
	Add(ctx context.Context, fragment string) (Match, error)
}

type MatcherFunc func(ctx context.Context, text string) (Match, error)

func (m MatcherFunc) Match(ctx context.Context, text string) (Match, error) {
	return m(ctx, text)
}

type Block struct {
	Direction Direction
	Term      string
}

// UnsafeError reports a blocked text. It is an [ErrUnsafeContent].
type UnsafeError struct {
	Block Block
}

func (u *UnsafeError) Error() string {
	if u == nil {
		return ErrUnsafeContent.Error()
	}
	if u.Block.Term == "" {
		return fmt.Sprintf("%s: %s blocked", ErrUnsafeContent, u.Block.Direction)
	}
	return fmt.Sprintf("%s: %s matched %q", ErrUnsafeContent, u.Block.Direction, u.Block.Term)
}

func (u *UnsafeError) Unwrap() error {
	return ErrUnsafeContent
}
