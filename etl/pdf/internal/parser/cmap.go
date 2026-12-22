// Copyright 2014 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parser

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"
)

const maximumCharacterCodeBytes = 4

type byteRange struct {
	low  string
	high string
}

type bfrange struct {
	lo  string
	hi  string
	dst Value
	// reach is the highest code covered by this range or any that follows it.
	reach string
}

func (b bfrange) compare(other bfrange) int {
	return cmp.Or(cmp.Compare(len(b.lo), len(other.lo)), strings.Compare(other.lo, b.lo))
}

type cmap struct {
	budget *budget
	space  [maximumCharacterCodeBytes][]byteRange
	bfchar map[string]string
	// Ordered by code length, then by descending low code, so that the ranges
	// able to hold a code start at the first one that does not begin after it.
	bfrange []bfrange
}

func (c *cmap) Decode(raw string) string {
	var runes []rune
	for len(raw) > 0 {
		c.budget.step(1)
		code, width := c.nextCode(raw)
		raw = raw[width:]
		if code == "" {
			c.budget.expand(utf8.UTFMax)
			runes = append(runes, noRune)
			continue
		}
		mapped, found := c.lookup(code)
		if !found {
			c.budget.expand(utf8.UTFMax)
			runes = append(runes, noRune)
			continue
		}
		c.budget.expand(int64(len(mapped)) * utf8.UTFMax)
		runes = append(runes, []rune(utf16Decode(mapped))...)
	}
	return string(runes)
}

func (c *cmap) nextCode(raw string) (string, int) {
	for width := 1; width <= len(c.space) && width <= len(raw); width++ {
		for _, interval := range c.space[width-1] {
			c.budget.step(1)
			if interval.low <= raw[:width] && raw[:width] <= interval.high {
				return raw[:width], width
			}
		}
	}
	return "", 1
}

func (c *cmap) lookup(code string) (string, bool) {
	c.budget.step(1)
	if mapped, found := c.bfchar[code]; found {
		return mapped, true
	}
	start, _ := slices.BinarySearchFunc(c.bfrange, bfrange{lo: code}, bfrange.compare)
	for _, mapping := range c.bfrange[start:] {
		c.budget.step(1)
		if len(mapping.lo) != len(code) || mapping.reach < code {
			break
		}
		if mapping.hi < code {
			continue
		}
		offset := beUint(code) - beUint(mapping.lo)
		switch mapping.dst.Kind() {
		case String:
			mapped := mapping.dst.RawString()
			if offset != 0 {
				mapped = addOffset(mapped, offset)
			}
			return mapped, true
		case Array:
			mapped := mapping.dst.Index(int(offset))
			return mapped.RawString(), mapped.Kind() == String
		default:
			return "", false
		}
	}
	return "", false
}

func (c *cmap) orderRanges() {
	slices.SortStableFunc(c.bfrange, bfrange.compare)
	for index := len(c.bfrange) - 1; index >= 0; index-- {
		mapping := &c.bfrange[index]
		mapping.reach = mapping.hi
		if index+1 < len(c.bfrange) && len(c.bfrange[index+1].lo) == len(mapping.lo) {
			mapping.reach = max(mapping.hi, c.bfrange[index+1].reach)
		}
	}
}

func readCmap(toUnicode Value) *cmap {
	if !toUnicode.Key("UseCMap").IsNull() {
		panic(fmt.Errorf("%w: inherited ToUnicode CMap", ErrUnsupportedFontEncoding))
	}
	n := -1
	m := cmap{budget: toUnicode.r.budget, bfchar: make(map[string]string)}
	ok := true
	Interpret(toUnicode, Value{}, func(stk *Stack, op string) {
		if !ok {
			return
		}
		switch op {
		case "findresource":
			stk.Pop()
			stk.Pop()
			stk.Push(newDict())
		case "begincmap":
			stk.Push(newDict())
		case "endcmap":
			stk.Pop()
		case "begincodespacerange":
			n = int(stk.Pop().Int64())
			m.budget.step(int64(n))
		case "endcodespacerange":
			if n < 0 {
				ok = false
				return
			}
			for i := 0; i < n; i++ {
				m.budget.objects(1)
				hi, lo := stk.Pop().RawString(), stk.Pop().RawString()
				if len(lo) == 0 || len(lo) > len(m.space) || len(lo) != len(hi) {
					ok = false
					return
				}
				m.space[len(lo)-1] = append(m.space[len(lo)-1], byteRange{lo, hi})
			}
			n = -1
		case "beginbfchar":
			n = int(stk.Pop().Int64())
			m.budget.step(int64(n))
		case "endbfchar":
			if n < 0 {
				panic("missing beginbfchar")
			}
			for i := 0; i < n; i++ {
				m.budget.objects(1)
				repl, orig := stk.Pop().RawString(), stk.Pop().RawString()
				if _, defined := m.bfchar[orig]; !defined {
					m.bfchar[orig] = repl
				}
			}
		case "beginbfrange":
			n = int(stk.Pop().Int64())
			m.budget.step(int64(n))
		case "endbfrange":
			if n < 0 {
				panic("missing beginbfrange")
			}
			for i := 0; i < n; i++ {
				m.budget.objects(1)
				dst, srcHi, srcLo := stk.Pop(), stk.Pop().RawString(), stk.Pop().RawString()
				m.bfrange = append(m.bfrange, bfrange{lo: srcLo, hi: srcHi, dst: dst})
			}
		case "defineresource":
			stk.Pop().Name()
			value := stk.Pop()
			stk.Pop().Name()
			stk.Push(value)
		default:
			panic(fmt.Errorf("%w: ToUnicode CMap operator %q", ErrUnsupportedFontEncoding, op))
		}
	})
	if !ok {
		return nil
	}
	m.orderRanges()
	return &m
}

func beUint(s string) uint32 {
	var v uint32
	for i := 0; i < len(s); i++ {
		v = v<<8 | uint32(s[i])
	}
	return v
}

func addOffset(s string, off uint32) string {
	b := []byte(s)
	carry := off
	for i := len(b) - 1; i >= 0 && carry > 0; i-- {
		sum := uint32(b[i]) + carry&0xff
		b[i] = byte(sum)
		carry = carry>>8 + sum>>8
	}
	return string(b)
}
