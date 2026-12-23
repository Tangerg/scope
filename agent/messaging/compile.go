package messaging

import (
	"context"
	"fmt"

	"github.com/samber/lo"

	"github.com/Tangerg/scope/agent/operation"
	"github.com/Tangerg/scope/agent/run"
	"github.com/Tangerg/scope/core/invocation"
)

// Deliverer sends signal to recipient if sender may do so. Sender is the
// process of the messaging Program; its parent is the process that started it.
//
// A nil error means that recipient admitted this Signal, now or in an earlier
// call with the same arguments. An error leaves the delivery Unknown, unless it
// is an invocation.Failure established from the recipient's own receipts. Calls
// may run concurrently.
type Deliverer interface {
	Deliver(ctx context.Context, sender, recipient run.ProcessID, signal run.Signal) error
}

type Config struct {
	Name        string
	Description string
	Deliverer   Deliverer
}

// Compile returns the Program that delivers its input. Each recipient takes a
// child of its own.
func Compile(build run.Build, config Config) (run.Program[Message, Receipt], error) {
	if lo.IsNil(config.Deliverer) {
		return run.Program[Message, Receipt]{}, fmt.Errorf("%w: messaging requires a Deliverer", run.ErrInvalidProgram)
	}
	return operation.Compile(build, operation.Config[Message, Receipt]{
		Name: config.Name, Description: config.Description,
		Safety: operation.Idempotent,
		Perform: func(ctx context.Context, request operation.Request[Message]) (Receipt, error) {
			signal, err := request.Input.signal(request.EffectID)
			if err != nil {
				return Receipt{}, &invocation.Failure{Kind: invocation.FailureNotExecuted, Cause: err}
			}
			if err := config.Deliverer.Deliver(ctx, request.EffectID.Process, request.Input.Recipient, signal); err != nil {
				return Receipt{}, err
			}
			return Receipt{SignalID: signal.ID()}, nil
		},
	})
}
