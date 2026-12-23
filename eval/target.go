package eval

import "context"

// Target runs the program under evaluation. Its input must not contain
// references or hidden tests, which belong to the assessments. Run honors ctx.
// It returns an error only without a usable [Execution]: a failure, a
// cancellation, or an exhausted budget is an Execution with a Reason. The
// output must not change after Run returns.
type Target[I, O any] interface {
	Run(ctx context.Context, input I) (Execution[O], error)
}

type TargetFunc[I, O any] func(context.Context, I) (Execution[O], error)

func (t TargetFunc[I, O]) Run(ctx context.Context, input I) (Execution[O], error) {
	return t(ctx, input)
}
