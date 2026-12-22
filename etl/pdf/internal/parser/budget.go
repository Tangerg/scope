package parser

import (
	"cmp"
	"context"
	"errors"
	"io"
)

// Untrusted object, graphics-state and form nesting must fail before exhausting
// the process stack or retaining an unbounded sequence of saved states.
const maxNestingDepth = 1000

var ErrBudget = errors.New("pdf: parser resource budget exhausted")

// Limits applies to one complete parse, including all pages. Decoded bytes count
// each stream decoding stage, conservative reservations for predictor buffers,
// and the extracted text.
type Limits struct {
	MaxWork         int64
	MaxDecodedBytes int64
	MaxObjects      int64
}

type budget struct {
	ctx              context.Context
	limits           Limits
	work             int64
	decoded          int64
	remainingObjects int64
	depth            int
	err              error
}

func newBudget(ctx context.Context, limits Limits) *budget {
	return &budget{ctx: ctx, limits: limits, work: limits.MaxWork, decoded: limits.MaxDecodedBytes, remainingObjects: limits.MaxObjects}
}

// cancellationInterval is how much of a resource may be spent between two looks
// at the context. The lexer spends one unit of work for every byte.
const cancellationInterval = 1024

func (b *budget) check() {
	if err := b.ctx.Err(); err != nil || b.err != nil {
		b.fail(err)
	}
}

// fail keeps the first failure, so a grant that ended stays ended after a page
// recovers from it.
func (b *budget) fail(err error) {
	b.err = cmp.Or(b.err, err)
	panic(b.err)
}

func (b *budget) consume(remaining *int64, amount int64) {
	if b.err != nil || amount < 0 || amount > *remaining {
		b.fail(ErrBudget)
	}
	before := *remaining / cancellationInterval
	*remaining -= amount
	if *remaining/cancellationInterval != before {
		b.check()
	}
}

func (b *budget) step(amount int64)    { b.consume(&b.work, amount) }
func (b *budget) expand(amount int64)  { b.consume(&b.decoded, amount) }
func (b *budget) objects(amount int64) { b.consume(&b.remainingObjects, amount) }

func (b *budget) enter() {
	b.step(1)
	b.checkDepth(b.depth + 1)
	b.depth++
}

func (b *budget) checkDepth(depth int) {
	if depth > maxNestingDepth {
		b.fail(ErrBudget)
	}
}

func (b *budget) leave() { b.depth-- }

type budgetReaderAt struct {
	source io.ReaderAt
	budget *budget
}

func (b *budgetReaderAt) ReadAt(data []byte, offset int64) (int, error) {
	b.budget.step(int64(len(data)) + 1)
	n, err := b.source.ReadAt(data, offset)
	b.budget.check()
	return n, err
}

type budgetReader struct {
	source io.Reader
	budget *budget
}

func (b *budgetReader) Read(data []byte) (int, error) {
	b.budget.step(1)
	if int64(len(data)) > b.budget.decoded {
		data = data[:b.budget.decoded+1]
	}
	n, err := b.source.Read(data)
	b.budget.expand(int64(n))
	return n, err
}
