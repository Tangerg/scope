package etl

import (
	"cmp"
	"context"
	"strings"
)

const defaultSeparator = "\n"

// SeparatorSplitterConfig configures a [SeparatorSplitter]. An empty Separator
// selects a newline.
type SeparatorSplitterConfig struct {
	Separator string
}

// SeparatorSplitter is a [TextSplitter] that cuts text at every separator.
type SeparatorSplitter struct {
	separator string
}

func NewSeparatorSplitter(config SeparatorSplitterConfig) (*SeparatorSplitter, error) {
	separator := cmp.Or(config.Separator, defaultSeparator)
	if err := validateTextEncoding(separator); err != nil {
		return nil, err
	}
	return &SeparatorSplitter{separator: separator}, nil
}

func (s *SeparatorSplitter) SplitText(ctx context.Context, text string) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validateTextEncoding(text); err != nil {
		return nil, err
	}
	return strings.Split(text, s.separator), nil
}
