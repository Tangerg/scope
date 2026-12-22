// Copyright 2014 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parser

// Pages visits the leaves of a page tree in document order.
type Pages struct {
	budget *budget
	count  int
	path   []pageBranch
}

type pageBranch struct {
	kids Value
	next int
}

// Count is the number of pages the document declares, which its tree need not
// contain.
func (p *Pages) Count() int {
	return p.count
}

// Next returns a page whose value is null once the tree is exhausted. A child
// that cannot be read takes one page's place, and the walk continues after it.
func (p *Pages) Next() (page Page, err error) {
	defer recoverTo(&err, func() { page = Page{} })
	for len(p.path) > 0 {
		p.budget.step(1)
		branch := &p.path[len(p.path)-1]
		if branch.next == branch.kids.Len() {
			p.path = p.path[:len(p.path)-1]
			continue
		}
		branch.next++
		kid := branch.kids.Index(branch.next - 1)
		switch kid.Key("Type").Name() {
		case pageTreeType:
			p.budget.checkDepth(len(p.path) + 1)
			p.path = append(p.path, pageBranch{kids: kid.Key("Kids")})
		case pageLeafType:
			return Page{kid}, nil
		}
	}
	return Page{}, nil
}

const (
	pageTreeType = "Pages"
	pageLeafType = "Page"
)

type Page struct {
	V Value
}

func (p Page) findInherited(key string) Value {
	for value := p.V; !value.IsNull(); value = value.Key("Parent") {
		if inherited := value.Key(key); !inherited.IsNull() {
			return inherited
		}
	}
	return Value{}
}

func (p Page) Resources() Value {
	return p.findInherited("Resources")
}

func (p Page) PlainText() (result string, err error) {
	defer recoverTo(&err, func() { result = "" })
	if p.V.IsNull() {
		return "", nil
	}
	content := p.V.Key("Contents")
	if content.IsNull() {
		return "", nil
	}
	resources := p.Resources()
	interpreter := textInterpreter{
		budget:        p.V.r.budget,
		text:          pageText{budget: p.V.r.budget},
		pageResources: resources,
		activeForms:   make(map[objptr]bool),
	}
	interpreter.interpret(content, &textState{resources: resources})
	return interpreter.text.builder.String(), nil
}
