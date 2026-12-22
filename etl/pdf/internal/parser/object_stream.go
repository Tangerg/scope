package parser

import (
	"bytes"
	"io"
	"math"
)

// objectStream retains the decoded container rather than all its members,
// because most of them describe structure that text extraction never visits.
type objectStream struct {
	budget  *budget
	data    []byte
	offsets map[uint32]int64
}

func readObjectStream(strm Value) *objectStream {
	grant := strm.r.budget
	count := strm.Key("N").Int64()
	grant.step(count)
	first := strm.Key("First").Int64()
	if first <= 0 {
		panic("missing First")
	}
	source := strm.Reader()
	defer source.Close()
	data, err := io.ReadAll(source)
	if err != nil {
		panic(err)
	}
	header := newBuffer(bytes.NewReader(data), 0, grant)
	header.allowEOF = true
	offsets := make(map[uint32]int64)
	for range count {
		id, validID := header.readToken().(int64)
		offset, validOffset := header.readToken().(int64)
		if !validID || id <= 0 || id > math.MaxUint32 {
			panic("invalid object stream identity")
		}
		if !validOffset || offset < 0 || offset > int64(len(data))-first {
			panic("invalid object stream offset")
		}
		offsets[uint32(id)] = first + offset
	}
	return &objectStream{budget: grant, data: data, offsets: offsets}
}

func (o *objectStream) object(id uint32) (object, bool) {
	offset, found := o.offsets[id]
	if !found {
		return nil, false
	}
	b := newBuffer(bytes.NewReader(o.data[offset:]), offset, o.budget)
	b.allowEOF = true
	return b.readObject(), true
}
