package filter

// Pruning duplicates within the original grouping preserves short-circuit
// order and cannot deepen the tree that Parse already validated.
func optimize(predicate Predicate) Predicate {
	switch node := predicate.(type) {
	case *UnaryExpr:
		right := optimize(node.right)
		if inner, ok := right.(*UnaryExpr); ok {
			return inner.right
		}
		if right == node.right {
			return node
		}
		return &UnaryExpr{operator: node.operator, right: right, start: node.start, end: node.end}
	case *BinaryExpr:
		if !node.operator.IsLogicalOperator() {
			return node
		}
		group := logicalGroup{operator: node.operator}
		return group.rewrite(node)
	default:
		panic("filter: optimizer received an unvalidated predicate")
	}
}

// One set covers an entire associative group, including operands exposed by
// canceling a pair of NOTs or by collapsing a nested group to one term.
type logicalGroup struct {
	operator Operator
	pair     [2]Predicate
	seen     map[string]struct{}
}

func (l *logicalGroup) rewrite(predicate Predicate) Predicate {
	switch node := predicate.(type) {
	case *UnaryExpr:
		if inner, ok := node.right.(*UnaryExpr); ok {
			return l.rewrite(inner.right)
		}
	case *BinaryExpr:
		if node.operator == l.operator {
			return l.join(node)
		}
	}
	term := optimize(predicate)
	if binary, ok := term.(*BinaryExpr); ok && binary.operator == l.operator {
		return l.join(binary)
	}

	return l.unique(term)
}

// A single binary needs just one comparison. Only longer chains justify
// indexing operands, especially when each operand is itself a large subtree.
func (l *logicalGroup) unique(term Predicate) Predicate {
	if l.seen == nil {
		for i, previous := range l.pair {
			if previous == nil {
				l.pair[i] = term
				return term
			}
			if previous.Equal(term) {
				return nil
			}
		}
		l.seen = make(map[string]struct{})
		for _, previous := range l.pair {
			l.seen[formatValidated(previous)] = struct{}{}
		}
	}

	// Canonical DSL retains literal kinds, exact numbers and grouping but
	// omits source positions, just like expression equality.
	key := formatValidated(term)
	if _, duplicate := l.seen[key]; duplicate {
		return nil
	}
	l.seen[key] = struct{}{}
	return term
}

func (l *logicalGroup) join(binary *BinaryExpr) Predicate {
	left := l.rewrite(binary.left.(Predicate))
	right := l.rewrite(binary.right.(Predicate))
	switch {
	case left == nil:
		return right
	case right == nil:
		return left
	case left == binary.left && right == binary.right:
		return binary
	default:
		return &BinaryExpr{left: left, operator: l.operator, right: right, start: binary.start, end: binary.end}
	}
}
