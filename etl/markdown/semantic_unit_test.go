package markdown_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/Tangerg/scope/etl/markdown"
)

func TestSplitterNamesTheIndivisibleUnit(t *testing.T) {
	cases := map[string]struct {
		source string
		unit   string
	}{
		"table row": {
			source: "| Name | Value |\n| --- | --- |\n| impossibly-long-row | value |",
			unit:   "table row",
		},
		"list item": {
			source: "- an item far longer than the configured chunk budget allows",
			unit:   "list item",
		},
		"fenced code line": {
			source: "```go\nconst indivisiblyLongIdentifierNameForThisTest = 1\n```",
			unit:   "code line",
		},
		"indented code line": {
			source: "    const indivisiblyLongIdentifierNameForThisTest = 1",
			unit:   "code line",
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			splitter := newSplitter(t, 25, 0)
			_, err := splitter.SplitText(t.Context(), testCase.source)
			if !errors.Is(err, markdown.ErrSemanticUnitTooLarge) {
				t.Fatalf("SplitText error = %v, want ErrSemanticUnitTooLarge", err)
			}
			if !strings.Contains(err.Error(), testCase.unit) || !strings.Contains(err.Error(), "25") {
				t.Fatalf("SplitText error = %v, want it to name the %s and the budget of 25", err, testCase.unit)
			}
		})
	}
}
