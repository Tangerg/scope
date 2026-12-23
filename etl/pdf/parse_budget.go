package pdf

import (
	"cmp"
	"errors"

	"github.com/Tangerg/scope/etl/pdf/internal/parser"
)

const (
	DefaultMaxParseWork    = 64 << 20
	DefaultMaxDecodedBytes = 64 << 20
	DefaultMaxObjects      = 1_000_000
)

var ErrParseBudget = parser.ErrBudget

// ParseBudget limits the work of one Read. MaxWork counts bytes read and
// scanned and objects visited. MaxDecodedBytes counts the output of every
// decoding stage and the extracted text. MaxObjects counts cross-reference
// entries and parsed values. A zero field selects its default. A Read that
// exceeds a limit returns [ErrParseBudget] and no documents.
type ParseBudget struct {
	MaxWork         int64
	MaxDecodedBytes int64
	MaxObjects      int64
}

func (p ParseBudget) limits() (parser.Limits, error) {
	if p.MaxWork < 0 || p.MaxDecodedBytes < 0 || p.MaxObjects < 0 {
		return parser.Limits{}, errors.New("pdf reader: parser resource limits must not be negative")
	}
	return parser.Limits{
		MaxWork:         cmp.Or(p.MaxWork, DefaultMaxParseWork),
		MaxDecodedBytes: cmp.Or(p.MaxDecodedBytes, DefaultMaxDecodedBytes),
		MaxObjects:      cmp.Or(p.MaxObjects, DefaultMaxObjects),
	}, nil
}
