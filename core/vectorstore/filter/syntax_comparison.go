package filter

func compare[L SelectorValue, R LiteralValue](left L, right R, operator Operator) Predicate {
	return comparison(leftOperand(left), operator, NewLiteral(right), Position{}, Position{})
}

func EQ[L SelectorValue, R LiteralValue](left L, right R) Predicate {
	return compare(left, right, OpEqual)
}

func NE[L SelectorValue, R LiteralValue](left L, right R) Predicate {
	return compare(left, right, OpNotEqual)
}

func LT[L SelectorValue, R Number | Literal](left L, right R) Predicate {
	return compare(left, right, OpLess)
}

func LE[L SelectorValue, R Number | Literal](left L, right R) Predicate {
	return compare(left, right, OpLessEqual)
}

func GT[L SelectorValue, R Number | Literal](left L, right R) Predicate {
	return compare(left, right, OpGreater)
}

func GE[L SelectorValue, R Number | Literal](left L, right R) Predicate {
	return compare(left, right, OpGreaterEqual)
}

func In[L SelectorValue, R LiteralValue](left L, right []R) Predicate {
	return membership(leftOperand(left), NewListLiteral(right), Position{}, Position{})
}

// Has tests whether a selected collection contains one complete scalar element.
// In tests a selected scalar against a supplied list.
func Has[L SelectorValue, R LiteralValue](left L, right R) Predicate {
	return comparison(leftOperand(left), OpHas, NewLiteral(right), Position{}, Position{})
}

func Like[L SelectorValue, R string | Literal](left L, right R) Predicate {
	return comparison(leftOperand(left), OpLike, NewLiteral(right), Position{}, Position{})
}

func IsNull[L SelectorValue](left L) Predicate {
	return comparison(leftOperand(left), OpIs, Literal{kind: LiteralNull, text: string(LiteralNull)}, Position{}, Position{})
}

func IsNotNull[L SelectorValue](left L) Predicate {
	return Not(IsNull(left))
}
