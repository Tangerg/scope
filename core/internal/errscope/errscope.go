// Package errscope owns the single-scope rule Core's outcome classifiers share.
// Transparent wrapping keeps one scope, so its cause may still speak for the
// enclosing call. A join of independent errors has no single cause that may
// speak for it, so the search stops there instead of letting either child
// decide the outcome, as errors.As would.
package errscope

import (
	"reflect"

	"github.com/samber/lo"
)

// Find returns the first T in err's single-scope chain.
//
//nolint:errorlint // errors.As would cross independent scopes at a join.
func Find[T error](err error) (T, bool) {
	for !lo.IsNil(err) {
		if target, found := err.(T); found {
			return target, true
		}
		err = cause(err)
	}
	var zero T
	return zero, false
}

// Is matches the current scope's own classifications, including one supplied
// by an outer error whose cause has independent children.
//
//nolint:errorlint // errors.Is searches all children of a join.
func Is(err, target error) bool {
	if lo.IsNil(target) {
		return false
	}
	comparable := reflect.TypeOf(target).Comparable()
	for !lo.IsNil(err) {
		if comparable && err == target {
			return true
		}
		if classifier, ok := err.(interface{ Is(error) bool }); ok && classifier.Is(target) {
			return true
		}
		err = cause(err)
	}
	return false
}

//nolint:errorlint // Each node owns one scope; see Find.
func cause(err error) error {
	switch wrapped := err.(type) {
	case interface{ Unwrap() error }:
		return wrapped.Unwrap()
	case interface{ Unwrap() []error }:
		var single error
		for _, candidate := range wrapped.Unwrap() {
			if candidate == nil {
				continue
			}
			if single != nil {
				return nil
			}
			single = candidate
		}
		return single
	default:
		return nil
	}
}
