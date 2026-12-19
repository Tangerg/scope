package filter

func And(left, right Predicate) Predicate {
	return junction(left, OpAnd, right, Position{}, Position{})
}

func Or(left, right Predicate) Predicate {
	return junction(left, OpOr, right, Position{}, Position{})
}

func Not(right Predicate) Predicate {
	return negation(right, Position{}, Position{})
}
