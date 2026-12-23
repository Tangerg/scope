package eval

import "context"

// Evaluator examines subjects. It must be safe for concurrent use, because an
// [Experiment] runs several cases at once.
type Evaluator[T any] interface {
	// Evaluate returns a valid report, which the caller owns. It honors ctx and
	// does not change subject. A report that comes with an error has no
	// meaning.
	Evaluate(ctx context.Context, subject T) (Report, error)
}

type EvaluatorFunc[T any] func(context.Context, T) (Report, error)

func (e EvaluatorFunc[T]) Evaluate(ctx context.Context, subject T) (Report, error) {
	return e(ctx, subject)
}
