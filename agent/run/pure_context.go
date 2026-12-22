package run

import "context"

// Restore is a pure reduction. Host values cannot become unrecorded inputs,
// while cancellation and deadlines still belong to the calling operation.
type pureContext struct{ context.Context }

func (r pureContext) Value(any) any { return nil }
