package json_test

import (
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	"github.com/Tangerg/scope/etl"
	etljson "github.com/Tangerg/scope/etl/json"
)

func read(t *testing.T, source string, config etljson.ReaderConfig) ([]string, error) {
	t.Helper()
	reader, err := etljson.NewReader(strings.NewReader(source), config)
	if err != nil {
		t.Fatal(err)
	}
	documents, err := reader.Read(t.Context())
	if err != nil {
		return nil, err
	}
	texts := make([]string, 0, len(documents))
	for _, doc := range documents {
		texts = append(texts, doc.Text)
	}
	return texts, nil
}

func TestReaderSplitsOnlyTopLevelArrays(t *testing.T) {
	cases := map[string]struct {
		source string
		want   []string
	}{
		"array":                {source: `[{"a":1},{"a":2},{"a":3}]`, want: []string{`{"a":1}`, `{"a":2}`, `{"a":3}`}},
		"empty array":          {source: `[]`, want: []string{}},
		"object":               {source: `{"a":1,"nested":[1,2,3]}`, want: []string{`{"a":1,"nested":[1,2,3]}`}},
		"string":               {source: `"just a string"`, want: []string{`"just a string"`}},
		"number":               {source: `42`, want: []string{`42`}},
		"null":                 {source: `null`, want: []string{`null`}},
		"array behind padding": {source: "  \n\t[1,2]", want: []string{`1`, `2`}},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			documents, err := read(t, testCase.source, etljson.ReaderConfig{})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(documents, testCase.want) {
				t.Fatalf("documents = %q, want %q", documents, testCase.want)
			}
		})
	}
}

func TestReaderPreservesJSONNumbersOutsideFloat64Range(t *testing.T) {
	for _, testCase := range []struct {
		source string
		want   []string
	}{
		{source: `1e400`, want: []string{`1e400`}},
		{source: `-1e400`, want: []string{`-1e400`}},
		{source: `{"large":1e400,"small":1e-400}`, want: []string{`{"large":1e400,"small":1e-400}`}},
		{source: `[1e400,{"small":1e-400}]`, want: []string{`1e400`, `{"small":1e-400}`}},
	} {
		t.Run(testCase.source, func(t *testing.T) {
			documents, err := read(t, testCase.source, etljson.ReaderConfig{})
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(documents, testCase.want) {
				t.Fatalf("document text = %q, want %q", documents, testCase.want)
			}
		})
	}
}

func TestReaderRejectsMalformedSourcesWithoutPartialOutput(t *testing.T) {
	cases := map[string]string{
		"truncated object": `{"a":`,
		"truncated array":  `[{"a":1},`,
		"trailing comma":   `[1,2,]`,
		"bare text":        `not json at all`,
		"empty":            ``,
	}
	for name, source := range cases {
		t.Run(name, func(t *testing.T) {
			documents, err := read(t, source, etljson.ReaderConfig{})
			if err == nil {
				t.Fatalf("malformed source produced %d documents", len(documents))
			}
			if documents != nil {
				t.Fatalf("a failed read still produced %d documents", len(documents))
			}
		})
	}
}

func TestReaderHonorsTheSourceBudget(t *testing.T) {
	large := "[" + strings.Repeat(`"padding",`, 100) + `"end"]`
	budget, err := etl.NewSourceBudget(16)
	if err != nil {
		t.Fatal(err)
	}
	documents, readErr := read(t, large, etljson.ReaderConfig{SourceBudget: budget})
	if !errors.Is(readErr, etl.ErrSourceTooLarge) {
		t.Fatalf("Read error = %v, want ErrSourceTooLarge", readErr)
	}
	if documents != nil {
		t.Fatalf("an over-budget read produced %d documents", len(documents))
	}
}

func TestReaderObservesCancellation(t *testing.T) {
	reader, err := etljson.NewReader(strings.NewReader(`[1,2,3]`), etljson.ReaderConfig{})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	documents, err := reader.Read(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Read error = %v, want context.Canceled", err)
	}
	if documents != nil {
		t.Fatalf("a canceled read produced %d documents", len(documents))
	}
}

type pointerReader struct{}

func (*pointerReader) Read([]byte) (int, error) { return 0, io.EOF }

func TestNewReaderRejectsANilSource(t *testing.T) {
	for _, source := range []io.Reader{nil, (*pointerReader)(nil)} {
		if _, err := etljson.NewReader(source, etljson.ReaderConfig{}); err == nil {
			t.Fatalf("NewReader accepted a nil source %#v", source)
		}
	}
}
