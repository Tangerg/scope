// Package errscope searches the causes of one error without crossing into the
// independent errors of a join, which [errors.As] and [errors.Is] do.
package errscope

import (
	"reflect"

	"github.com/samber/lo"
)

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

//nolint:errorlint // errors.Is searches all children of a join.
func Is(err, target error) bool {
	if lo.IsNil(target) {
		return false
	}
	isComparable := reflect.TypeOf(target).Comparable()
	for !lo.IsNil(err) {
		if isComparable && err == target {
			return true
		}
		if classifier, ok := err.(interface{ Is(error) bool }); ok && classifier.Is(target) {
			return true
		}
		err = cause(err)
	}
	return false
}

//nolint:errorlint // errors.Unwrap stops at every join.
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
