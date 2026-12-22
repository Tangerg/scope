package origin_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/core/document"
	"github.com/Tangerg/scope/etl"
	"github.com/Tangerg/scope/etl/internal/origin"
)

func TestOriginalBytesRequireACompleteRead(t *testing.T) {
	raw := []byte("original")
	limit, err := etl.NewSourceBudget(int64(len(raw) - 1))
	if err != nil {
		t.Fatal(err)
	}
	data, p, err := origin.Read(t.Context(), bytes.NewReader(raw), limit, "edition")
	if !errors.Is(err, etl.ErrSourceTooLarge) || data != nil || p != nil {
		t.Fatalf("partially attested input: %q %+v %v", data, p, err)
	}
	data, p, err = origin.Read(t.Context(), strings.NewReader("original"), etl.SourceBudget{}, "")
	if err != nil || !bytes.Equal(data, raw) || p != nil || origin.Span(p, 0, int64(len(raw))) != nil {
		t.Fatalf("anonymous input: %q %+v %v", data, p, err)
	}
}

func TestSplitLocationsCannotEscapeCancellationOrAliasSource(t *testing.T) {
	p := document.NewProvenance("edition", []byte("original"))
	p.Bytes = &document.ByteRange{End: 8}
	exact := origin.Span(p, 1, 5)
	exact.Bytes.End = 4
	if p.Bytes.End != 8 {
		t.Fatal("exact slice mutated the source range")
	}
	docs := []*document.Document{{Text: "left"}, {Text: "right"}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, in := range [][]*document.Document{nil, docs} {
		out, err := origin.Parts(ctx, p, in)
		if !errors.Is(err, context.Canceled) || out != nil {
			t.Fatalf("canceled read exposed %v, %v", out, err)
		}
	}
	out, err := origin.Parts(t.Context(), p, docs)
	if err != nil || len(out) != 2 {
		t.Fatalf("parts=%v, %v", out, err)
	}
	for i, d := range out {
		if d.Provenance.Bytes != nil || d.Provenance.Revision != p.Revision || len(d.Provenance.Chunks) != 1 || d.Provenance.Chunks[0] != (document.Chunk{Index: i, Total: 2}) {
			t.Fatalf("nonverbatim part: %+v", d.Provenance)
		}
	}
}

func TestStreamSpendsItsOneAttemptOnAnAdmittedRead(t *testing.T) {
	const content = "original"
	source := strings.NewReader(content)
	if _, err := origin.NewStream(source, " \t", etl.SourceBudget{}); !errors.Is(err, document.ErrInvalidDocument) {
		t.Fatalf("blank source name: %v", err)
	}
	if _, err := origin.NewStream((*strings.Reader)(nil), "original.txt", etl.SourceBudget{}); !errors.Is(err, etl.ErrNilSource) {
		t.Fatalf("nil source: %v", err)
	}
	stream, err := origin.NewStream(source, "original.txt", etl.SourceBudget{})
	if err != nil {
		t.Fatal(err)
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, readErr := stream.Read(canceled); !errors.Is(readErr, context.Canceled) || source.Len() != len(content) {
		t.Fatalf("canceled attempt: unread=%d error=%v", source.Len(), readErr)
	}
	data, p, err := stream.Read(t.Context())
	if err != nil || string(data) != content || p == nil || p.Source != "original.txt" {
		t.Fatalf("valid attempt: data=%q provenance=%v error=%v", data, p, err)
	}
	if _, _, err := stream.Read(t.Context()); !errors.Is(err, etl.ErrSourceConsumed) {
		t.Fatalf("second attempt: %v", err)
	}
}
