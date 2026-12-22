package parser

import (
	"bytes"
	"compress/zlib"
	"encoding/ascii85"
	"errors"
	"io"
	"strings"
	"testing"
)

func literalValue(t *testing.T, data object) Value {
	t.Helper()
	return Value{r: &Reader{budget: parserBudget(t), resolving: make(map[objptr]bool)}, data: data}
}

func testStream(t *testing.T, source []byte, header dict) Value {
	t.Helper()
	if header == nil {
		header = make(dict)
	}
	header["Length"] = int64(len(source))
	reader := &Reader{f: bytes.NewReader(source), end: int64(len(source)), budget: parserBudget(t), resolving: make(map[objptr]bool)}
	return Value{r: reader, data: stream{hdr: header}}
}

func decodeText(font *Font, raw string) string {
	text := pageText{budget: font.V.r.budget}
	font.textDecoder().decode(&text, raw)
	return text.builder.String()
}

func TestFontEncodingsRespectTheirDeclaredCharacterMaps(t *testing.T) {
	for _, sample := range []struct {
		encoding  object
		raw, want string
	}{
		{name("WinAnsiEncoding"), "\x80A", "€A"},
		{name("MacRomanEncoding"), "\x80A", "ÄA"},
		{name("WinAnsiEncoding"), "\x00\x1f\xa0\xad", "\x00\x1f\u00a0\u00ad"},
		{name("MacRomanEncoding"), "\x00\x1f\xca\xf0", "\x00\x1f\u00a0\uf8ff"},
		{name("StandardEncoding"), "\x00\x1f\x7f\x80\xff", "�����"},
		{name("UniGB-UCS2-H"), "\x00A\x00B", "AB"},
		{name("UniGB-UCS2-H"), "\xd8\x3d\xde\x00\x00A", "😀A"},
		{name("UniGB-UCS2-H"), "\xd8\x3d\x00A\xde\x00\xd8\x3d", "\uFFFDA\uFFFD\uFFFD"},
		{nil, "\x80A", "�A"},
		{dict{"Differences": array{int64(65), name("Euro"), name("B"), int64(67), name("A")}}, "ABC", "€BA"},
	} {
		font := Font{V: literalValue(t, dict{"Subtype": name("Type1"), "BaseFont": name("Helvetica"), "Encoding": sample.encoding})}
		decoder := font.textDecoder()
		if got := decodeText(&font, sample.raw); got != sample.want {
			t.Fatalf("encoding=%v result=%q want=%q", sample.encoding, got, sample.want)
		}
		if font.textDecoder() != decoder {
			t.Fatal("font did not reuse its frozen decoder")
		}
	}
}

func TestGlyphSequencesConsumeTheirExpandedByteBudget(t *testing.T) {
	const glyphText = "\u0631\ufef3\ufe8e\u0644"
	const repetitions = 8
	want := strings.Repeat(glyphText, repetitions)
	for _, limit := range []int{len(want) - 1, len(want)} {
		value := literalValue(t, dict{"Subtype": name("Type1"), "BaseFont": name("Helvetica"), "Encoding": dict{
			"BaseEncoding": name("WinAnsiEncoding"), "Differences": array{int64('A'), name("rehyehaleflamarabic")},
		}})
		value.r.budget = newBudget(t.Context(), Limits{MaxWork: 10_000, MaxDecodedBytes: int64(limit), MaxObjects: 100})
		font := Font{V: value}
		var got string
		var err error
		func() {
			defer recoverTo(&err, func() { got = "" })
			got = decodeText(&font, strings.Repeat("A", repetitions))
		}()
		if limit < len(want) {
			if got != "" || !errors.Is(err, ErrBudget) {
				t.Fatalf("undersized expanded budget: text=%q error=%v", got, err)
			}
			continue
		}
		if got != want || err != nil {
			t.Fatalf("exact expanded budget: text=%q error=%v; want %q", got, err, want)
		}
	}
}

func TestUnicodeCMapsSupportScalarAndArrayRangesAcrossByteBoundaries(t *testing.T) {
	for _, sample := range []struct{ mapping, raw, want string }{
		{"1 beginbfchar <0041> <0042> endbfchar", "\x00A", "B"},
		{"1 beginbfrange <0001> <0003> <0061> endbfrange", "\x00\x01\x00\x02\x00\x03", "abc"},
		{"1 beginbfrange <00fe> <0101> [<0041> <0042> <0043> <0044>] endbfrange", "\x00\xfe\x01\x00\x01\x01", "ACD"},
		{"1 beginbfrange <0001> <0001> [false] endbfrange", "\x00\x01", "�"},
		{"1 beginbfrange <0001> <0001> false endbfrange", "\x00\x01", "�"},
		{"2 beginbfrange <0000> <00ff> <0000> <0041> <0042> <0061> endbfrange", "\x00@\x00A\x00B\x00C", "@abC"},
		{"1 beginbfrange <0041> <0041> <0061> endbfrange 1 beginbfrange <0041> <0041> <0062> endbfrange", "\x00A", "a"},
		{"1 beginbfrange <0041> <0041> <0061> endbfrange 1 beginbfchar <0041> <0062> endbfchar", "\x00A", "b"},
		{"1 beginbfrange <004100> <00ff00> <0061> endbfrange", "\x00A", "�"},
		{"1 beginbfchar <0041> <0061> endbfchar 1 beginbfchar <0041> <0062> endbfchar", "\x00A", "a"},
		{"", "\x00A", "�"},
		{"", "A", "�"},
	} {
		program := "/CIDInit /ProcSet findresource begin 12 dict begin /CMapName /Scope def 1 begincodespacerange <0000> <ffff> endcodespacerange " + sample.mapping + " CMapName currentdict /CMap defineresource pop end end"
		unicode := testStream(t, []byte(program), nil)
		font := Font{V: Value{r: unicode.r, data: dict{"Encoding": name("Identity-H"), "ToUnicode": unicode.data}}}
		if got := decodeText(&font, sample.raw); got != sample.want {
			t.Fatalf("map=%s result=%q want=%q", sample.mapping, got, sample.want)
		}
	}
}

func TestFilteredStreamsHaveTheSameBytesUnderSmallReads(t *testing.T) {
	plain := []byte("text with spaces and exact bytes\n")
	var compressed bytes.Buffer
	writer := zlib.NewWriter(&compressed)
	if _, err := writer.Write(plain); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	encoded := make([]byte, ascii85.MaxEncodedLen(len(plain)))
	count := ascii85.Encode(encoded, plain)
	encoded = append(encoded[:count], '~', '>')
	for _, sample := range []struct {
		wire   []byte
		header dict
	}{
		{plain, nil},
		{compressed.Bytes(), dict{"Filter": name("FlateDecode")}},
		{compressed.Bytes(), dict{"Filter": name("FlateDecode"), "DecodeParms": dict{"Predictor": int64(predictorNone)}}},
		{encoded, dict{"Filter": name("ASCII85Decode")}},
		{encoded, dict{"Filter": name("ASCII85Decode"), "DecodeParms": dict{}}},
		{compressed.Bytes(), dict{"Filter": array{name("FlateDecode")}, "DecodeParms": array{nil}}},
	} {
		source := testStream(t, sample.wire, sample.header).Reader()
		var result bytes.Buffer
		for {
			data := make([]byte, 3)
			n, err := source.Read(data)
			result.Write(data[:n])
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		if err := source.Close(); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(result.Bytes(), plain) {
			t.Fatalf("decoded=%q want=%q", result.Bytes(), plain)
		}
	}
}

func TestFilterParametersCannotSilentlyBecomeDefaults(t *testing.T) {
	for _, parameters := range []object{true, int64(12), name("default")} {
		var err error
		func() {
			defer recoverTo(&err, func() {})
			testStream(t, []byte("encoded"), dict{"Filter": name("FlateDecode"), "DecodeParms": parameters}).Reader()
		}()
		if err == nil {
			t.Fatalf("invalid parameters silently ignored: %v", parameters)
		}
	}
}

func TestPNGUpReconstructsRowsAndRejectsOtherFilters(t *testing.T) {
	reader := &pngUpReader{r: bytes.NewReader([]byte{2, 1, 2, 3, 2, 3, 3, 3}), hist: make([]byte, 4), tmp: make([]byte, 4)}
	got, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(got, []byte{1, 2, 3, 4, 5, 6}) {
		t.Fatalf("PNG-Up=%v %v", got, err)
	}
	invalid := &pngUpReader{r: bytes.NewReader([]byte{1, 2}), hist: make([]byte, 2), tmp: make([]byte, 2)}
	if _, err := io.ReadAll(invalid); err == nil {
		t.Fatal("another row filter was interpreted as PNG-Up")
	}
}

func TestResourceBudgetIncludesNestedLexingAndObjectResolution(t *testing.T) {
	grant := parserBudget(t)
	grant.depth = maxNestingDepth
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		newBuffer(bytes.NewReader([]byte("null")), 0, grant).readObject()
	}()
	cause, _ := recovered.(error)
	if !errors.Is(cause, ErrBudget) {
		t.Fatalf("nested parse escaped its shared depth budget: %v", recovered)
	}
}

func TestGraphicsStateNestingUsesTheParseDepthLimit(t *testing.T) {
	content := testStream(t, []byte(strings.Repeat("q ", maxNestingDepth+1)), nil)
	page := Page{V: Value{r: content.r, data: dict{"Contents": content.data}}}
	if text, err := page.PlainText(); text != "" || !errors.Is(err, ErrBudget) {
		t.Fatalf("unbounded graphics state: text=%q error=%v", text, err)
	}
}

func TestPageTreeNestingUsesTheParseDepthLimit(t *testing.T) {
	root := literalValue(t, dict{"Type": name("Pages")})
	cycle := root.data.(dict)
	cycle["Kids"] = array{cycle}
	pages := Pages{budget: root.r.budget, path: []pageBranch{{kids: root.Key("Kids")}}}
	if page, err := pages.Next(); !page.V.IsNull() || !errors.Is(err, ErrBudget) || len(pages.path) > maxNestingDepth {
		t.Fatalf("unbounded page tree: page=%v error=%v depth=%d", page, err, len(pages.path))
	}
}
