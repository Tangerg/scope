package filter

// Pruning duplicates within the original grouping preserves short-circuit
// order and cannot deepen the tree that Parse already validated.
func optimize(node Predicate) Predicate {
	if node.operator == OpNot {
		child := node.right
		right := optimize(child)
		if right.operator == OpNot {
			return right.right
		}
		if right == child {
			return node
		}
		return negation(right, node.start, node.end)
	}
	if !node.operator.IsLogicalOperator() {
		return node
	}
	group := logicalGroup{operator: node.operator}
	return group.join(node)
}

// One set covers an entire associative group, including operands exposed by
// canceling a pair of NOTs or by collapsing a nested group to one term.
type logicalGroup struct {
	operator Operator
	pair     [2]Predicate
	seen     map[string]struct{}
}

func (l *logicalGroup) rewrite(node Predicate) Predicate {
	if node.operator == OpNot {
		if inner := node.right; inner.operator == OpNot {
			return l.rewrite(inner.right)
		}
	}
	if node.operator == l.operator {
		return l.join(node)
	}
	term := optimize(node)
	if term.operator == l.operator {
		return l.join(term)
	}
	return l.unique(term)
}

// A single binary needs just one comparison. Only longer chains justify
// indexing operands, especially when each operand is itself a large subtree.
func (l *logicalGroup) unique(term Predicate) Predicate {
	if l.seen == nil {
		for i, previous := range l.pair {
			if previous.IsZero() {
				l.pair[i] = term
				return term
			}
			if previous.Equal(term) {
				return Predicate{}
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
		return Predicate{}
	}
	l.seen[key] = struct{}{}
	return term
}

func (l *logicalGroup) join(binary Predicate) Predicate {
	left := l.rewrite(binary.left)
	right := l.rewrite(binary.right)
	switch {
	case left.IsZero():
		return right
	case right.IsZero():
		return left
	case left == binary.left && right == binary.right:
		return binary
	default:
		return junction(left, l.operator, right, binary.start, binary.end)
	}
}
