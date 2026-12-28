// Copyright 2014 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parser

import "slices"

type Stack struct {
	budget *budget
	stack  []Value
}

func (s *Stack) Len() int {
	return len(s.stack)
}

func (s *Stack) Push(v Value) {
	s.budget.objects(1)
	s.stack = append(s.stack, v)
}

func (s *Stack) Pop() Value {
	s.budget.step(1)
	n := len(s.stack)
	if n == 0 {
		return Value{}
	}
	v := s.stack[n-1]
	s.stack[n-1] = Value{}
	s.stack = s.stack[:n-1]
	return v
}

func (s *Stack) Take() []Value {
	s.budget.step(int64(len(s.stack)))
	values := s.stack
	s.stack = s.stack[:0]
	return values
}

func newDict() Value {
	return Value{nil, objptr{}, make(dict)}
}

// Interpret runs the program in strm. It executes the operators on
// dictionaries and inline images itself and passes every other one to do.
func Interpret(strm, resources Value, do func(stk *Stack, op string)) {
	source := &contentStream{source: strm}
	defer source.Close()
	input := newBuffer(source, 0, strm.r.budget)
	input.allowEOF = true
	input.allowObjptr = false
	input.allowStream = false

	program := interpreter{input: input, resources: resources, stack: Stack{budget: strm.r.budget}}
	for {
		tok := input.readToken()
		if isEOF(tok) {
			return
		}
		op, isKeyword := tok.(keyword)
		if !isKeyword || beginsObject(op) {
			input.unreadToken(tok)
			program.stack.Push(Value{nil, objptr{}, input.readObject()})
			continue
		}
		if !program.execute(op) {
			do(&program.stack, string(op))
		}
	}
}

func beginsObject(op keyword) bool {
	switch op {
	case "null", "[", "]", "<<", ">>":
		return true
	default:
		return false
	}
}

type interpreter struct {
	input     *buffer
	resources Value
	stack     Stack
	dicts     []dict
}

// execute reports whether op is one of its own operators or a defined name.
func (i *interpreter) execute(op keyword) bool {
	switch op {
	case inlineImageBegin:
		if i.stack.Len() != 0 {
			panic("inline image BI takes no operands")
		}
		image := inlineImage{input: i.input, resources: i.resources}
		image.skip()
	case inlineImageData, inlineImageEnd:
		panic("inline image operator outside BI/EI")
	case "dict":
		i.stack.Pop()
		i.stack.Push(newDict())
	case "currentdict":
		i.stack.Push(Value{nil, objptr{}, i.currentDict()})
	case "begin":
		d, ok := i.stack.Pop().data.(dict)
		if !ok {
			panic("cannot begin non-dict")
		}
		i.dicts = append(i.dicts, d)
	case "end":
		if len(i.dicts) == 0 {
			panic("mismatched begin/end")
		}
		i.dicts = i.dicts[:len(i.dicts)-1]
	case "def":
		value := i.stack.Pop()
		key, ok := i.stack.Pop().data.(name)
		if !ok {
			panic("dictionary key is not a name")
		}
		i.currentDict()[key] = value.data
	case "pop":
		i.stack.Pop()
	default:
		return i.pushDefinition(name(op))
	}
	return true
}

func (i *interpreter) currentDict() dict {
	if len(i.dicts) == 0 {
		panic("no current dictionary")
	}
	return i.dicts[len(i.dicts)-1]
}

func (i *interpreter) pushDefinition(key name) bool {
	for _, d := range slices.Backward(i.dicts) {
		i.input.budget.step(1)
		if value, defined := d[key]; defined {
			i.stack.Push(Value{nil, objptr{}, value})
			return true
		}
	}
	return false
}
