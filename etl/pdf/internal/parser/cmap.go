// Copyright 2014 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parser

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

const maximumCharacterCodeBytes = 4

type byteRange struct {
	low  string
	high string
}

type bfrange struct {
	lo    string
	hi    string
	dst   Value
	reach string
}

func (b bfrange) compare(other bfrange) int {
	return cmp.Or(cmp.Compare(len(b.lo), len(other.lo)), strings.Compare(other.lo, b.lo))
}

type cmap struct {
	budget  *budget
	space   [maximumCharacterCodeBytes][]byteRange
	bfchar  map[string]string
	bfrange []bfrange
	mapped  []byte
}

func (c *cmap) decode(text *pageText, raw string) {
	for len(raw) > 0 {
		c.budget.step(1)
		code, width := c.nextCode(raw)
		raw = raw[width:]
		if code == "" || !c.lookup(code) {
			text.writeRune(noRune)
			continue
		}
		text.writeUTF16(c.mapped)
	}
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

func (c *cmap) lookup(code string) bool {
	c.budget.step(1)
	if mapped, found := c.bfchar[code]; found {
		c.mapped = append(c.mapped[:0], mapped...)
		return true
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
			c.mapped = append(c.mapped[:0], mapping.dst.RawString()...)
			addOffset(c.mapped, offset)
			return true
		case Array:
			mapped := mapping.dst.Index(int(offset))
			c.mapped = append(c.mapped[:0], mapped.RawString()...)
			return mapped.Kind() == String
		default:
			return false
		}
	}
	return false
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
	m := &cmap{budget: toUnicode.r.budget, bfchar: make(map[string]string)}
	// count is the operand of the last begin operator.
	count := -1
	Interpret(toUnicode, Value{}, func(stk *Stack, op string) {
		switch op {
		case "findresource":
			stk.Pop()
			stk.Pop()
			stk.Push(newDict())
		case "begincmap":
			stk.Push(newDict())
		case "endcmap":
			stk.Pop()
		case "begincodespacerange", "beginbfchar", "beginbfrange":
			count = int(stk.Pop().Int64())
			m.budget.step(int64(count))
		case "endcodespacerange":
			m.addCodespaceRanges(stk, count)
			count = -1
		case "endbfchar":
			m.addCharacters(stk, count)
		case "endbfrange":
			m.addRanges(stk, count)
		case "defineresource":
			stk.Pop()
			value := stk.Pop()
			stk.Pop()
			stk.Push(value)
		default:
			panic(fmt.Errorf("%w: ToUnicode CMap operator %q", ErrUnsupportedFontEncoding, op))
		}
	})
	m.orderRanges()
	return m
}

func (c *cmap) addCodespaceRanges(stk *Stack, count int) {
	if count < 0 {
		panic("missing begincodespacerange")
	}
	for range count {
		c.budget.objects(1)
		high, low := stk.Pop().RawString(), stk.Pop().RawString()
		if len(low) == 0 || len(low) > len(c.space) || len(low) != len(high) {
			panic("invalid ToUnicode codespace range")
		}
		c.space[len(low)-1] = append(c.space[len(low)-1], byteRange{low: low, high: high})
	}
}

func (c *cmap) addCharacters(stk *Stack, count int) {
	if count < 0 {
		panic("missing beginbfchar")
	}
	for range count {
		c.budget.objects(1)
		mapped, code := stk.Pop().RawString(), stk.Pop().RawString()
		if _, defined := c.bfchar[code]; !defined {
			c.bfchar[code] = mapped
		}
	}
}

func (c *cmap) addRanges(stk *Stack, count int) {
	if count < 0 {
		panic("missing beginbfrange")
	}
	for range count {
		c.budget.objects(1)
		dst, hi, lo := stk.Pop(), stk.Pop().RawString(), stk.Pop().RawString()
		c.bfrange = append(c.bfrange, bfrange{lo: lo, hi: hi, dst: dst})
	}
}

func beUint(s string) uint32 {
	var v uint32
	for i := range len(s) {
		v = v<<8 | uint32(s[i])
	}
	return v
}

func addOffset(b []byte, carry uint32) {
	for i := len(b) - 1; i >= 0 && carry > 0; i-- {
		sum := uint32(b[i]) + carry&0xff
		b[i] = byte(sum)
		carry = carry>>8 + sum>>8
	}
}
