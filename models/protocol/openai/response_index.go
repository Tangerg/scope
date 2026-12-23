package openai

import (
	"strconv"

	"github.com/openai/openai-go/v4/packages/respjson"
)

// The SDK can decode a quoted or fractional number as an index, and a missing
// one as zero.
func responseIndex(field respjson.Field) (int64, bool) {
	i, err := strconv.ParseInt(field.Raw(), 10, 0)
	return i, err == nil && i >= 0
}
