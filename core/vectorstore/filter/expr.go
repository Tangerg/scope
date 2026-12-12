package filter

import (
	"errors"
	"fmt"

	"github.com/samber/lo"
)

type Expr interface {
	// Start returns the inclusive source position of the first token. Trees built
	// programmatically use a zero position.
	Start() Position
	// End returns the exclusive source position after the last token. Trees built
	// programmatically use a zero position.
	End() Position
	// Equal compares semantic tree shape and values, ignoring pointer identity.
	// It must be total for every valid Expr implementation.
	Equal(Expr) bool
	snapshot(*treeSnapshot) Expr
}

type Selector interface {
	Expr
	// Path returns an independently owned metadata path whose first segment is
	// the identifier key. It fails when the selector contains an invalid
	// identifier or index expression.
	Path() ([]PathSegment, error)
	selector()
}

// Predicate is a complete boolean expression. Clone it before giving its nodes
// to a collaborator that must not change the original query.
type Predicate interface {
	Expr
	fmt.Stringer
	// Validate proves the complete subtree is structurally legal before a
	// formatter, matcher, or backend compiler observes it.
	Validate() error
	predicate()
}

func equalExpr(left, right Expr) bool {
	leftNil := lo.IsNil(left)
	rightNil := lo.IsNil(right)
	if leftNil || rightNil {
		return leftNil && rightNil
	}
	return left.Equal(right)
}

// The same expression may occur on several paths in either graph. Equality
// compares the pair once, independent of whether both graphs share its nodes.
type expressionPair struct{ left, right Expr }

func equalPredicates(left, right Expr, seen map[expressionPair]bool) bool {
	switch node := left.(type) {
	case *BinaryExpr:
		other, ok := right.(*BinaryExpr)
		if !ok || node == nil || other == nil || node.operator != other.operator {
			return false
		}
		if !node.operator.IsLogicalOperator() {
			return equalExpr(node.left, other.left) && equalExpr(node.right, other.right)
		}
		pair := expressionPair{node, other}
		if seen[pair] {
			return true
		}
		seen[pair] = true
		return equalPredicates(node.left, other.left, seen) && equalPredicates(node.right, other.right, seen)
	case *UnaryExpr:
		other, ok := right.(*UnaryExpr)
		if !ok || node == nil || other == nil || node.operator != other.operator {
			return false
		}
		pair := expressionPair{node, other}
		if seen[pair] {
			return true
		}
		seen[pair] = true
		return equalPredicates(node.right, other.right, seen)
	default:
		return equalExpr(left, right)
	}
}

// maxPredicateDepth bounds how deeply predicates nest, counting both
// parentheses and the left-deep chains that AND and OR build. Formatting,
// comparison, optimization, matching and backend compilers recurse over the
// tree, and a stack overflow is a fatal error no caller can recover from, so
// a tree from untrusted input must be rejected before any of them walks it.
const maxPredicateDepth = 1024

func validatePredicate(root Predicate) error {
	_, err := make(predicateHeights).measure(root, maxPredicateDepth)
	return err
}

// A shared branch has one height but may be reached with different remaining
// depths. Zero marks a node on the current path, so only a back edge is cyclic.
type predicateHeights map[Predicate]int

func (p predicateHeights) measure(predicate Predicate, remaining int) (int, error) {
	switch predicate.(type) {
	case *BinaryExpr, *UnaryExpr:
	default:
		return 0, fmt.Errorf("filter: unsupported predicate %T", predicate)
	}
	height, seen := p[predicate]
	if remaining == 0 || height > remaining {
		return 0, fmt.Errorf("filter: predicate nests deeper than %d levels", maxPredicateDepth)
	}
	if seen {
		if height == 0 {
			return 0, errors.New("filter: cyclic predicate")
		}
		return height, nil
	}

	p[predicate] = 0
	height = 1
	switch node := predicate.(type) {
	case *BinaryExpr:
		if err := node.validateNode(); err != nil {
			return 0, err
		}
		if node.operator.IsLogicalOperator() {
			left, err := p.measure(node.left.(Predicate), remaining-1)
			if err != nil {
				return 0, err
			}
			right, err := p.measure(node.right.(Predicate), remaining-1)
			if err != nil {
				return 0, err
			}
			height += max(left, right)
		}
	case *UnaryExpr:
		if err := node.validateNode(); err != nil {
			return 0, err
		}
		right, err := p.measure(node.right, remaining-1)
		if err != nil {
			return 0, err
		}
		height += right
	}
	p[predicate] = height
	return height, nil
}

func validateSelector(expr Expr) error {
	switch node := expr.(type) {
	case *Ident:
		return node.validateNode()
	case *IndexExpr:
		return node.validateNode()
	default:
		if lo.IsNil(expr) {
			return errors.New("selector is nil")
		}
		return fmt.Errorf("expected identifier or index, got %T at %s", expr, expr.Start())
	}
}
