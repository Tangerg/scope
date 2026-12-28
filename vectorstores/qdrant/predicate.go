package qdrant

import (
	"fmt"

	sdkqdrant "github.com/qdrant/go-client/qdrant"

	"github.com/Tangerg/scope/core/vectorstore"
	"github.com/Tangerg/scope/core/vectorstore/filter"
	"github.com/Tangerg/scope/vectorstores/protocol/keyword"
)

func nativeFilter(predicate filter.Predicate) (*sdkqdrant.Filter, error) {
	if predicate.IsZero() {
		return nil, nil
	}
	cond, err := nativeCondition(predicate)
	if err != nil {
		return nil, err
	}
	return &sdkqdrant.Filter{Must: []*sdkqdrant.Condition{cond}}, nil
}

func nativeCondition(expr filter.Predicate) (*sdkqdrant.Condition, error) {
	switch expr.Operator() {
	case filter.OpNot:
		right, err := nativeCondition(expr.Right())
		if err != nil {
			return nil, err
		}
		return mustNot(right), nil
	case filter.OpAnd, filter.OpOr:
		return nativeJunction(expr)
	}
	condition, ok, err := keyword.Lower(expr)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, fmt.Errorf("%w: qdrant cannot lower %s", vectorstore.ErrUnsupportedFilter, expr)
	}
	term := sdkqdrant.NewMatchKeyword(termsField, condition.Term)
	if condition.Negated {
		return mustNot(term), nil
	}
	return term, nil
}

func nativeJunction(e filter.Predicate) (*sdkqdrant.Condition, error) {
	left, err := nativeCondition(e.Left())
	if err != nil {
		return nil, err
	}
	right, err := nativeCondition(e.Right())
	if err != nil {
		return nil, err
	}
	terms := []*sdkqdrant.Condition{left, right}
	if e.Operator() == filter.OpAnd {
		return sdkqdrant.NewFilterAsCondition(&sdkqdrant.Filter{Must: terms}), nil
	}
	return sdkqdrant.NewFilterAsCondition(&sdkqdrant.Filter{Should: terms}), nil
}

func mustNot(condition *sdkqdrant.Condition) *sdkqdrant.Condition {
	return sdkqdrant.NewFilterAsCondition(&sdkqdrant.Filter{MustNot: []*sdkqdrant.Condition{condition}})
}
