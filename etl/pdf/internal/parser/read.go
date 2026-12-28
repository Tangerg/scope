// Copyright 2014 The Go Authors.  All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package parser

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
)

type Reader struct {
	budget     *budget
	resolving  map[objptr]bool
	f          io.ReaderAt
	end        int64
	xref       []xref
	trailer    dict
	trailerptr objptr
	key        []byte
	useAES     bool

	objects       map[objptr]object
	objectStreams map[objptr]*objectStream
	fonts         map[objptr]*Font
}

var headerPattern = regexp.MustCompile(`^%PDF-(\d\.\d)[\r\n]`)

func NewReader(ctx context.Context, f io.ReaderAt, size int64, limits Limits, userPassword []byte) (r *Reader, err error) {
	defer recoverTo(&err, func() { r = nil })

	grant := newBudget(ctx, limits)
	f = &budgetReaderAt{source: f, budget: grant}

	buf := make([]byte, len("%PDF-1.7\r\n"))
	if _, readErr := f.ReadAt(buf, 0); readErr != nil {
		return nil, readErr
	}
	header := headerPattern.FindSubmatch(buf)
	if header == nil {
		return nil, errors.New("not a PDF file: invalid header")
	}
	if version := string(header[1]); version < "1.0" || version > "1.7" {
		return nil, fmt.Errorf("unsupported PDF: version %s", version)
	}
	end := size
	const endChunk = 100
	tailSize := min(int64(endChunk), size)
	buf = make([]byte, tailSize)
	if _, readErr := f.ReadAt(buf, end-tailSize); readErr != nil {
		return nil, readErr
	}
	for len(buf) > 0 && (buf[len(buf)-1] == '\n' || buf[len(buf)-1] == '\r') {
		buf = buf[:len(buf)-1]
	}
	buf = bytes.TrimRight(buf, "\r\n\t ")
	if !bytes.HasSuffix(buf, []byte("%%EOF")) {
		return nil, errors.New("not a PDF file: missing %%EOF")
	}
	i := findLastLine(buf, "startxref")
	if i < 0 {
		return nil, errors.New("malformed PDF: missing final startxref")
	}

	r = &Reader{
		f:             f,
		end:           end,
		budget:        grant,
		resolving:     make(map[objptr]bool),
		objects:       make(map[objptr]object),
		objectStreams: make(map[objptr]*objectStream),
		fonts:         make(map[objptr]*Font),
	}
	pos := end - tailSize + int64(i)
	b := newBuffer(io.NewSectionReader(f, pos, end-pos), pos, grant)
	if b.readToken() != keyword("startxref") {
		return nil, errors.New("malformed PDF: missing startxref")
	}
	startxref, ok := b.readToken().(int64)
	if !ok {
		return nil, errors.New("malformed PDF: startxref not followed by integer")
	}
	if startxref < 0 || startxref >= r.end {
		return nil, errors.New("malformed PDF: invalid startxref")
	}
	loader := xrefLoader{reader: r, visited: make(map[int64]bool), newestSize: -1}
	xref, trailerptr, trailer, err := loader.load(startxref)
	if err != nil {
		return nil, err
	}
	r.xref = xref
	r.trailer = trailer
	r.trailerptr = trailerptr
	if trailer["Encrypt"] == nil {
		return r, nil
	}
	if err = r.initEncrypt(userPassword); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Reader) Trailer() Value {
	return Value{r, r.trailerptr, r.trailer}
}

func findLastLine(buf []byte, s string) int {
	bs := []byte(s)
	end := len(buf)
	for {
		i := bytes.LastIndex(buf[:end], bs)
		if i <= 0 || i+len(bs) >= len(buf) {
			return -1
		}
		if (buf[i-1] == '\n' || buf[i-1] == '\r') && (buf[i+len(bs)] == '\n' || buf[i+len(bs)] == '\r') {
			return i
		}
		end = i
	}
}

type Value struct {
	r    *Reader
	ptr  objptr
	data any
}

func (v Value) IsNull() bool {
	return v.data == nil
}

type ValueKind int

const (
	Null ValueKind = iota
	Bool
	Integer
	Real
	String
	Name
	Dict
	Array
	Stream
)

func (v Value) Kind() ValueKind {
	switch v.data.(type) {
	default:
		return Null
	case bool:
		return Bool
	case int64:
		return Integer
	case float64:
		return Real
	case string:
		return String
	case name:
		return Name
	case dict:
		return Dict
	case array:
		return Array
	case stream:
		return Stream
	}
}

func (v Value) Int64() int64 {
	x, ok := v.data.(int64)
	if !ok {
		return 0
	}
	return x
}

func (v Value) RawString() string {
	x, ok := v.data.(string)
	if !ok {
		return ""
	}
	return x
}

func (v Value) Name() string {
	x, ok := v.data.(name)
	if !ok {
		return ""
	}
	return string(x)
}

func (v Value) Key(key string) Value {
	x, ok := v.data.(dict)
	if !ok {
		strm, ok := v.data.(stream)
		if !ok {
			return Value{}
		}
		x = strm.hdr
	}
	return v.r.resolve(v.ptr, x[name(key)])
}

func (v Value) Index(i int) Value {
	x, ok := v.data.(array)
	if !ok || i < 0 || i >= len(x) {
		return Value{}
	}
	return v.r.resolve(v.ptr, x[i])
}

func (v Value) Len() int {
	x, ok := v.data.(array)
	if !ok {
		return 0
	}
	return len(x)
}

func (r *Reader) resolve(parent objptr, x any) Value {
	if r != nil {
		r.budget.step(1)
	}
	if ptr, ok := x.(objptr); ok {
		x = r.load(ptr)
		parent = ptr
	}
	switch x := x.(type) {
	case nil, bool, int64, float64, string, name, dict, array, stream:
		return Value{r, parent, x}
	default:
		panic(fmt.Sprintf("unexpected value type %T", x))
	}
}

func (r *Reader) load(ptr objptr) object {
	r.budget.enter()
	defer r.budget.leave()
	if value, loaded := r.objects[ptr]; loaded {
		return value
	}
	if r.resolving[ptr] {
		panic("cyclic object reference")
	}
	r.resolving[ptr] = true
	defer delete(r.resolving, ptr)

	if ptr.id >= uint32(len(r.xref)) {
		return nil
	}
	entry := r.xref[ptr.id]
	if !entry.resolves(ptr) {
		return nil
	}
	var value object
	if entry.kind == xrefCompressed {
		value = r.compressedObject(entry.stream, ptr)
	} else {
		value = r.uncompressedObject(entry.offset, ptr)
	}
	r.objects[ptr] = value
	return value
}

func (r *Reader) uncompressedObject(offset int64, ptr objptr) object {
	b := newBuffer(io.NewSectionReader(r.f, offset, r.end-offset), offset, r.budget)
	b.key = r.key
	b.useAES = r.useAES
	obj := b.readObject()
	def, ok := obj.(objdef)
	if !ok {
		panic(fmt.Sprintf("object %d %d is not at offset %d", ptr.id, ptr.gen, offset))
	}
	if def.ptr != ptr {
		panic(fmt.Sprintf("object %d %d is defined as %d %d", ptr.id, ptr.gen, def.ptr.id, def.ptr.gen))
	}
	return def.obj
}

func (r *Reader) compressedObject(container, ptr objptr) object {
	strm := r.resolve(objptr{}, container)
	for {
		if strm.Kind() != Stream {
			panic("not a stream")
		}
		if strm.Key("Type").Name() != "ObjStm" {
			panic("not an object stream")
		}
		members, opened := r.objectStreams[strm.ptr]
		if !opened {
			members = readObjectStream(strm)
			r.objectStreams[strm.ptr] = members
		}
		if value, found := members.object(ptr.id); found {
			return value
		}
		strm = strm.Key("Extends")
		if strm.Kind() != Stream {
			panic("cannot find object in stream")
		}
	}
}

func (r *Reader) font(resources Value, name string) *Font {
	fonts := resources.Key("Font")
	value := fonts.Key(name)
	if value.Kind() != Dict {
		panic(fmt.Sprintf("missing font resource %q", name))
	}
	if value.ptr == fonts.ptr {
		return &Font{V: value}
	}
	font := r.fonts[value.ptr]
	if font == nil {
		font = &Font{V: value}
		r.fonts[value.ptr] = font
	}
	return font
}

type errorReadCloser struct {
	err error
}

func (e *errorReadCloser) Read([]byte) (int, error) {
	return 0, e.err
}

func (e *errorReadCloser) Close() error {
	return e.err
}

func (v Value) Reader() (result io.ReadCloser) {
	var closers []io.Closer
	defer func() {
		if result == nil {
			for _, closer := range closers {
				closer.Close()
			}
		}
	}()
	x, ok := v.data.(stream)
	if !ok {
		return &errorReadCloser{errors.New("malformed PDF: stream not present")}
	}
	streamLen := v.Key("Length").Int64()
	if streamLen < 0 || x.offset < 0 || x.offset > v.r.end || streamLen > v.r.end-x.offset {
		panic("invalid stream length")
	}
	if streamLen == 0 {
		return io.NopCloser(bytes.NewReader(nil))
	}
	var rd io.Reader
	rd = io.NewSectionReader(v.r.f, x.offset, streamLen)
	if v.r.key != nil {
		rd = decryptStream(v.r.key, v.r.useAES, x.ptr, rd)
	}
	filter := v.Key("Filter")
	param := v.Key("DecodeParms")
	switch filter.Kind() {
	default:
		panic("invalid stream Filter")
	case Null:
	case Name:
		rd = streamFilter(filter.Name()).decode(rd, param, v.r.budget, &closers)
	case Array:
		if filter.Len() > maxStreamFilters {
			panic(ErrBudget)
		}
		for i := range filter.Len() {
			rd = streamFilter(filter.Index(i).Name()).decode(rd, param.Index(i), v.r.budget, &closers)
		}
	}

	if filter.IsNull() || filter.Kind() == Array && filter.Len() == 0 {
		rd = &budgetReader{source: rd, budget: v.r.budget}
	}
	return &filteredReader{Reader: rd, closers: closers}
}

func (r *Reader) initEncrypt(userPassword []byte) error {
	trailer := r.Trailer()
	handler, err := newSecurityHandler(trailer.Key("Encrypt"), trailer.Key("ID").Index(0))
	if err != nil {
		return err
	}
	r.key, err = handler.fileKey(userPassword)
	if err != nil {
		return err
	}
	r.useAES = handler.aes
	return nil
}

func (r *Reader) Pages() (pages *Pages, err error) {
	defer recoverTo(&err, func() { pages = nil })
	root := r.Trailer().Key("Root").Key("Pages")
	pages = &Pages{budget: r.budget, count: int(root.Key("Count").Int64())}
	if root.Key("Type").Name() == pageTreeType {
		pages.path = []pageBranch{{kids: root.Key("Kids")}}
	}
	return pages, nil
}
